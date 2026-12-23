package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"dred/internal/catalog"
)

// Some providers hand over no name a person would want shown (a Bezgelor account
// has only an email, which DRED never shows). Such an account is made without a
// name, and chooses its public one, once, before it does anything else here.

type nameData struct{ Name, Return, Error string }

// checkPublicName tidies a chosen name and says what is wrong with it, if anything.
func checkPublicName(raw string) (name, msg string) {
	name = strings.Join(strings.Fields(raw), " ")
	if n := utf8.RuneCountInString(name); !utf8.ValidString(name) || n < 2 || n > 32 {
		return name, "A name is 2 to 32 characters."
	}
	letter := false
	for _, c := range name {
		letter = letter || unicode.IsLetter(c)
		if !unicode.IsLetter(c) && !unicode.IsMark(c) && !unicode.IsDigit(c) && !strings.ContainsRune(" -_.'", c) {
			return name, "A name is letters, digits, spaces and - _ . ' only."
		}
	}
	if !letter {
		return name, "A name needs at least one letter."
	}
	if reservedHandles[strings.ToLower(strings.ReplaceAll(name, " ", "-"))] {
		return name, "That name is reserved."
	}
	return name, ""
}

// nameless sends a signed-in account without a name to the page that asks for one,
// and reports whether it did. Signing in or out, the API and fixed files still work.
func nameless(w http.ResponseWriter, r *http.Request, v *viewer) bool {
	if v.Pending || v.User.DisplayName != "" || r.URL.Path == "/account/name" || r.URL.Path == "/account/name/check" || r.URL.Path == "/signout" || r.URL.Path == "/healthz" {
		return false
	}
	for _, p := range []string{"/static/", "/auth/", "/api/", "/app/"} {
		if strings.HasPrefix(r.URL.Path, p) {
			return false
		}
	}
	to := "/account/name"
	if r.Method == http.MethodGet && r.URL.Path != "/" {
		to += "?return=" + url.QueryEscape(r.URL.RequestURI())
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
	return true
}

func (s *Server) namePage(w http.ResponseWriter, r *http.Request) {
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	}
	if v.User.DisplayName != "" {
		http.Redirect(w, r, "/account", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "name", "Your name", nameData{Return: safeReturn(r.URL.Query().Get("return"))})
}

const nameTakenMessage = "Someone here has that name already."

// A check never reserves a name. Saving still checks availability in the UPDATE.
func (s *Server) nameCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v := viewerFrom(r)
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if v == nil || v.User.DisplayName != "" || r.ParseForm() != nil || !s.checkPost(r) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	name, msg := checkPublicName(r.PostFormValue("name"))
	if msg == "" {
		taken, err := s.store.DisplayNameTaken(r.Context(), name)
		if err != nil {
			s.log.Error("check display name", "err", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if taken {
			msg = nameTakenMessage
		}
	}
	if msg != "" {
		http.Error(w, msg, http.StatusUnprocessableEntity)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) nameSave(w http.ResponseWriter, r *http.Request) {
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	ret := safeReturn(r.PostFormValue("return"))
	name, msg := checkPublicName(r.PostFormValue("name"))
	if msg == "" {
		switch err := s.store.SetDisplayName(r.Context(), v.User.ID, name); {
		case errors.Is(err, catalog.ErrNameTaken):
			msg = nameTakenMessage
		case errors.Is(err, catalog.ErrConflict): // chosen already, in another tab
			http.Redirect(w, r, "/account", http.StatusSeeOther)
			return
		case err != nil:
			s.serverError(w, r, err)
			return
		}
	}
	if msg != "" {
		s.render(w, r, http.StatusUnprocessableEntity, "name", "Your name", nameData{Name: name, Return: ret, Error: msg})
		return
	}
	s.audit(r, v.User.ID, "account.name", "user:"+itoa(v.User.ID), name)
	http.Redirect(w, r, ret, http.StatusSeeOther)
}
