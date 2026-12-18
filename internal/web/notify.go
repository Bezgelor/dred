package web

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dred/internal/catalog"
)

// verifiedEmail is the address of an account's verified identity, "" if none:
// DRED mails only an address a provider vouched for.
func (s *Server) verifiedEmail(ctx context.Context, userID int64) string {
	ids, err := s.store.Identities(ctx, userID)
	if err != nil {
		return ""
	}
	for _, id := range ids {
		if id.EmailVerified && id.Email != "" {
			return id.Email
		}
	}
	return ""
}

// notifyUser mails an account a short plain notice in the background, if DRED
// has a mail server and the account has a verified address. A slow or failing
// mail server never holds up a request, and nothing here can fail one.
func (s *Server) notifyUser(userID int64, subject, body string) {
	if s.mailer == nil || userID == 0 {
		return
	}
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		to := s.verifiedEmail(ctx, userID)
		if to == "" {
			return
		}
		if err := s.mailer.Send(ctx, to, s.cfg.SiteName+": "+subject, body+"\n\n--\n"+s.cfg.SiteName+" at "+s.cfg.BaseURL+"\nThis is an automatic notice; replies are not read.\n"); err != nil {
			s.log.Error("mail", "user", userID, "err", err)
		}
	}()
}

func (s *Server) releaseURL(p catalog.Project, rel catalog.Release) string {
	return s.cfg.BaseURL + "/p/" + p.ID + "/v/" + rel.Version.String()
}

func (s *Server) mailHeld(p catalog.Project, rel catalog.Release) {
	s.notifyUser(rel.UploadedBy, fmt.Sprintf("%s %s is waiting for a moderator", p.Name, rel.Version),
		fmt.Sprintf("%s %s was uploaded and is held for a moderator to look at before it is public.\nWhy: %s.\n\nYou will get another message when it is decided.\n%s",
			p.Name, rel.Version, rel.HoldReason, s.releaseURL(p, rel)))
}

func (s *Server) mailDecision(p catalog.Project, rel catalog.Release, verb, reason string) {
	body := fmt.Sprintf("%s %s was %s.\n", p.Name, rel.Version, verb)
	if reason != "" {
		body += "Reason: " + reason + "\n"
	}
	s.notifyUser(rel.UploadedBy, fmt.Sprintf("%s %s %s", p.Name, rel.Version, verb), body+"\n"+s.releaseURL(p, rel))
}

// mailReport tells a project's owners that a report was filed, never who filed it or what a claim says.
func (s *Server) mailReport(p catalog.Project, kind catalog.ReportKind) {
	what := "A report (" + string(kind) + ")"
	if kind == catalog.ReportCopyright {
		what = "A copyright claim"
	}
	for _, o := range p.Owners {
		s.notifyUser(o.ID, "a report was filed on "+p.Name, what+" was filed on "+p.Name+". The moderators will look at it and decide; you do not need to do anything now.\n"+s.cfg.BaseURL+"/p/"+p.ID)
	}
}

// mailDependents tells the owners of every project with a published release
// that depends on rel that it was withdrawn or deleted (spec 3.1), once per
// owner and project, naming their releases that need a new version.
func (s *Server) mailDependents(ctx context.Context, p catalog.Project, rel catalog.Release, verb, reason string) {
	deps, err := s.store.DependentReleases(ctx, p.ID, rel.Version)
	if err != nil {
		s.log.Error("dependents of a release", "project", p.ID, "version", rel.Version.String(), "err", err)
		return
	}
	byProject := map[string][]string{}
	var order []string
	for _, d := range deps {
		if byProject[d.ProjectID] == nil {
			order = append(order, d.ProjectID)
		}
		byProject[d.ProjectID] = append(byProject[d.ProjectID], d.Version.String())
	}
	for _, id := range order {
		dp, err := s.store.Project(ctx, id)
		if err != nil {
			continue
		}
		body := fmt.Sprintf("%s %s, which %s %s depends on, was %s.\n", p.Name, rel.Version, dp.Name, strings.Join(byProject[id], ", "), verb)
		if reason != "" {
			body += "Reason: " + reason + "\n"
		}
		body += "\nPlayers installing your release will be offered another version of " + p.Name + " if there is one. Consider publishing a release that depends on a version that is still available.\n" +
			s.releaseURL(p, rel) + "\n" + s.cfg.BaseURL + "/p/" + dp.ID
		for _, o := range dp.Owners {
			s.notifyUser(o.ID, fmt.Sprintf("a dependency of %s was %s", dp.Name, verb), body)
		}
	}
}
