package web

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"dred/internal/catalog"
)

// An account's handle is its name on the forge (spec 7): chosen once, before
// its first forge sign-in, and never changed or reused.

var handleRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}[a-z0-9]$`)

// reservedHandles would read as the forge's or DRED's own pages and accounts.
var reservedHandles = map[string]bool{
	"admin": true, "administrator": true, "root": true, "dred": true, "dred-admin": true, "forge": true, "forgejo": true, "gitea": true,
	"bezgelor": true, "staff": true, "moderator": true, "moderators": true, "support": true, "help": true, "security": true, "abuse": true,
	"api": true, "assets": true, "avatars": true, "attachments": true, "explore": true, "login": true, "logout": true, "signin": true,
	"signup": true, "user": true, "users": true, "org": true, "orgs": true, "repo": true, "repos": true, "settings": true,
	"notifications": true, "issues": true, "pulls": true, "milestones": true, "new": true, "projects": true, "ghost": true,
	"system": true, "noreply": true, "no-reply": true, "actions": true, "packages": true, "swagger": true, "metrics": true,
}

type handleData struct {
	Handle, Return, Error string
	Org                   string
}

func (s *Server) checkHandle(h string) string {
	switch {
	case !handleRe.MatchString(h) || strings.Contains(h, "--"):
		return "A handle is 3 to 32 lower case letters, digits and single dashes, starting with a letter."
	case reservedHandles[h] || h == s.cfg.Forge.Org:
		return "That handle is reserved."
	}
	return ""
}

func (s *Server) handlePage(w http.ResponseWriter, r *http.Request) {
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin?return=/account/handle", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "handle", "Your handle", handleData{Handle: v.User.Handle, Return: safeReturn(r.URL.Query().Get("return")), Org: s.cfg.Forge.Org})
}

func (s *Server) handleSave(w http.ResponseWriter, r *http.Request) {
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin?return=/account/handle", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	ret := safeReturn(r.PostFormValue("return"))
	h := strings.TrimSpace(r.PostFormValue("handle"))
	d := handleData{Handle: v.User.Handle, Return: ret, Org: s.cfg.Forge.Org}
	if v.User.Handle != "" {
		d.Error = "Your handle is set, and it does not change."
		s.render(w, r, http.StatusConflict, "handle", "Your handle", d)
		return
	}
	if msg := s.checkHandle(h); msg != "" {
		d.Error = msg
		s.render(w, r, http.StatusUnprocessableEntity, "handle", "Your handle", d)
		return
	}
	switch err := s.store.SetHandle(r.Context(), v.User.ID, h); {
	case errors.Is(err, catalog.ErrNameTaken):
		d.Error = "That handle is taken."
		s.render(w, r, http.StatusUnprocessableEntity, "handle", "Your handle", d)
		return
	case errors.Is(err, catalog.ErrConflict):
		d.Error = "Your handle is set, and it does not change."
		s.render(w, r, http.StatusConflict, "handle", "Your handle", d)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.audit(r, v.User.ID, "account.handle", "user:"+itoa(v.User.ID), h)
	u := v.User
	u.Handle = h
	// The forge account is made at the first forge sign-in too; this is early, not required.
	if err := s.ensureForgeAccount(r.Context(), u); err != nil {
		s.log.Error("forge account", "user", u.ID, "err", err)
	}
	http.Redirect(w, r, ret, http.StatusSeeOther)
}
