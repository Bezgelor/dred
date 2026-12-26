package web

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"dred/internal/catalog"
	"dred/internal/config"
)

// Reports and copyright claims (spec 3.7): anyone can report a project or a
// release, and anyone can send a takedown claim; both land in the moderators'
// queue. A report is not an action: a moderator decides what, if anything, to do.

const (
	maxReportDetail = 2000
	minReportDetail = 10
)

type reportData struct {
	P       catalog.Project
	Claim   bool
	Done    bool
	Version string
	Kind    string
	Detail  string
	Name    string // a claim's claimant
	Contact string
	Sign    string
	Error   string
	Agent   config.Agent // who receives claims, from the config
}

var reportKinds = []catalog.ReportKind{catalog.ReportMalware, catalog.ReportStolen, catalog.ReportBroken, catalog.ReportAbuse, catalog.ReportOther}

func (s *Server) reportProject(w http.ResponseWriter, r *http.Request) (catalog.Project, bool) {
	p, ok, err := s.visibleProject(r, r.PathValue("id"))
	if err != nil {
		s.serverError(w, r, err)
		return p, false
	}
	if !ok {
		s.notFound(w, r)
		return p, false
	}
	return p, true
}

func (s *Server) renderReport(w http.ResponseWriter, r *http.Request, status int, d reportData) {
	title := "Report " + d.P.Name
	if d.Claim {
		title = "Copyright claim: " + d.P.Name
	}
	d.Agent = s.cfg.ClaimsAgent
	s.render(w, r, status, "report", title, d)
}

func (s *Server) reportForm(claim bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.reportProject(w, r)
		if !ok {
			return
		}
		s.renderReport(w, r, http.StatusOK, reportData{P: p, Claim: claim, Version: r.URL.Query().Get("v"), Kind: string(catalog.ReportMalware)})
	}
}

func (s *Server) reportSubmit(claim bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.reportProject(w, r)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if err := r.ParseForm(); err != nil || !s.checkPost(r) {
			s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
			return
		}
		g := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
		d := reportData{P: p, Claim: claim, Version: g("version"), Kind: g("kind"), Detail: g("detail"), Name: g("name"), Contact: g("contact"), Sign: g("signature")}
		if !s.reportLimit.Allow(s.clientAddr(r)) {
			d.Error = "Too many reports from this address. Wait a few minutes."
			s.renderReport(w, r, http.StatusTooManyRequests, d)
			return
		}
		rep := catalog.Report{ProjectID: p.ID, Detail: d.Detail, CreatedAt: s.now()}
		if v := viewerFrom(r); v != nil {
			rep.ReporterID = v.User.ID
		}
		if d.Version != "" {
			if _, err := catalog.ParseVersion(d.Version); err != nil {
				d.Version = ""
			} else {
				rep.Version = d.Version
			}
		}
		switch n := utf8.RuneCountInString(d.Detail); {
		case n < minReportDetail:
			d.Error = "Say what is wrong, in a sentence or two."
		case n > maxReportDetail:
			d.Error = "At most 2,000 characters."
		}
		if claim {
			rep.Kind = catalog.ReportCopyright
			switch {
			case d.Error != "":
			case d.Name == "" || utf8.RuneCountInString(d.Name) > 120:
				d.Error = "Your name, or your organisation's: up to 120 characters."
			case !strings.Contains(d.Contact, "@") || len(d.Contact) > 200 || strings.ContainsAny(d.Contact, " \r\n"):
				d.Error = "An email address we can reach you at."
			case r.PostFormValue("good_faith") != "on" || r.PostFormValue("accurate") != "on":
				d.Error = "Tick both statements to send a claim."
			case d.Sign == "" || utf8.RuneCountInString(d.Sign) > 120:
				d.Error = "Type your full name as your signature."
			}
			rep.Claimant, rep.Contact = d.Name, d.Contact
			rep.Detail = d.Detail + "\n\nStatements ticked: a good-faith belief that the use is not authorised by the owner, its agent or the law; the notice is accurate, and the sender is the owner or authorised to act for them.\nSigned: " + d.Sign
		} else {
			rep.Kind = catalog.ReportKind(d.Kind)
			if d.Error == "" && (!rep.Kind.Valid() || rep.Kind == catalog.ReportCopyright) {
				d.Error = "Choose what is wrong. For a copyright claim use the claim form."
			}
		}
		if d.Error != "" {
			s.renderReport(w, r, http.StatusUnprocessableEntity, d)
			return
		}
		saved, err := s.store.CreateReport(r.Context(), rep)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		actor := int64(0)
		if rep.ReporterID != 0 {
			actor = rep.ReporterID
		}
		s.audit(r, actor, "report."+string(rep.Kind), "project:"+p.ID, "report "+itoa(saved.ID))
		s.mailReport(p, rep.Kind)
		s.renderReport(w, r, http.StatusCreated, reportData{P: p, Claim: claim, Done: true})
	}
}

type reportItem struct {
	R catalog.Report
	P catalog.Project
}

// closeReport closes a report with the moderator's note.
func (s *Server) closeReport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		s.notFound(w, r)
		return
	}
	note, msg := reasonFrom(r)
	if msg != "" {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "A note is needed", "Say what was decided: it is kept with the report. "+msg)
		return
	}
	switch err := s.store.ResolveReport(r.Context(), id, viewerFrom(r).User.ID, note, s.now()); {
	case errors.Is(err, catalog.ErrNotFound):
		s.errorPage(w, r, http.StatusConflict, "Already closed", "That report is not open.")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "report.close", "report:"+itoa(id), note)
	http.Redirect(w, r, "/staff/queue#reports", http.StatusSeeOther)
}

// setProjectState lets a moderator hide a project (or bring it back), with a reason in the audit log.
func (s *Server) setProjectState(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p, ok := s.reportProject(w, r)
	if !ok {
		return
	}
	state := catalog.ProjectState(r.PostFormValue("state"))
	if state != catalog.StateHidden && state != catalog.StateListed {
		s.errorPage(w, r, http.StatusBadRequest, "Bad request", "Choose hidden or listed.")
		return
	}
	reason, msg := reasonFrom(r)
	if msg != "" {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "A reason is needed", msg)
		return
	}
	if err := s.saveProject(r.Context(), p, state, func() error { return s.store.SetProjectState(r.Context(), p.ID, state) }); err != nil {
		if errors.Is(err, errArchiveForge) || errors.Is(err, catalog.ErrConflict) {
			s.errorPage(w, r, http.StatusConflict, "Project not changed", "Check the project and its hosted source, then retry.")
			return
		}
		s.serverError(w, r, err)
		return
	}

	s.audit(r, viewerFrom(r).User.ID, "project.state", "project:"+p.ID, string(p.State)+" to "+string(state)+": "+reason)
	http.Redirect(w, r, "/p/"+p.ID, http.StatusSeeOther)
}
