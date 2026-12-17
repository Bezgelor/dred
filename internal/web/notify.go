package web

import (
	"context"
	"fmt"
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
