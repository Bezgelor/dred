package web

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"dred/internal/auth"
	"dred/internal/catalog"
	"dred/internal/config"
)

type signinData struct {
	Return string
	Local  bool
	Error  string
	Name   string
}

func (s *Server) signinPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "signin", "Sign in", signinData{Return: safeReturn(r.URL.Query().Get("return")), Local: s.cfg.LocalPasswords})
}

func (s *Server) redirectURI(provider string) string {
	return s.cfg.BaseURL + "/auth/" + url.PathEscape(provider) + "/callback"
}

// authLogin starts a sign-in (or, with link=1, the link of another identity
// to the signed-in account): state, nonce and PKCE verifier are kept server
// side, and the state is bound to this browser by a cookie.
func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	p, ok := s.byName[r.PathValue("provider")]
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.authLimit.Allow("login:" + s.clientAddr(r)) {
		s.errorPage(w, r, http.StatusTooManyRequests, "Slow down", "Too many sign-in attempts from this address. Wait a minute.")
		return
	}
	ls := catalog.LoginState{State: auth.RandomToken(24), Provider: p.Name(), Nonce: auth.RandomToken(24), Verifier: auth.NewVerifier(),
		ReturnTo: safeReturn(r.URL.Query().Get("return")), CreatedAt: s.now()}
	if r.URL.Query().Get("link") == "1" {
		v := viewerFrom(r)
		if v == nil {
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		}
		if v.User.DisplayName == "" {
			http.Redirect(w, r, "/account/name", http.StatusSeeOther)
			return
		}
		ls.LinkUserID, ls.ReturnTo = v.User.ID, "/account"
	}
	target, err := p.AuthURL(r.Context(), ls.State, ls.Nonce, auth.Challenge(ls.Verifier), s.redirectURI(p.Name()))
	if err != nil {
		s.log.Error("sign-in provider unavailable", "provider", p.Name(), "err", err)
		s.errorPage(w, r, http.StatusBadGateway, "Sign-in unavailable", "The sign-in provider "+p.Label()+" did not answer. Try again later.")
		return
	}
	if err := s.store.PutLoginState(r.Context(), ls); err != nil {
		s.serverError(w, r, err)
		return
	}
	// Lax, not Strict: the provider sends the browser back with a cross-site GET.
	s.setCookie(w, loginCookie, ls.State, "/auth/", int(loginTTL.Seconds()), http.SameSiteLaxMode)
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) authCallback(w http.ResponseWriter, r *http.Request) {
	p, ok := s.byName[r.PathValue("provider")]
	if !ok {
		s.notFound(w, r)
		return
	}
	q := r.URL.Query()
	s.setCookie(w, loginCookie, "", "/auth/", -1, http.SameSiteLaxMode)
	c, err := s.readCookie(r, loginCookie)
	state := q.Get("state")
	if e := q.Get("error"); e != "" {
		if err == nil && state != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) == 1 {
			s.store.TakeLoginState(r.Context(), state, s.now().Add(-loginTTL)) // this sign-in is over
		}
		if e == "access_denied" { // the person pressed Cancel there: their choice, not a failure
			s.render(w, r, http.StatusOK, "cancelled", "Sign-in cancelled", p.Label())
			return
		}
		s.log.Warn("sign-in refused", "provider", p.Name(), "error", e[:min(len(e), 100)])
		switch e {
		case "interaction_required", "login_required", "consent_required", "account_selection_required":
			s.errorPage(w, r, http.StatusUnauthorized, "One more step at "+p.Label(), p.Label()+" needs something from you before it can sign you in here, such as confirming your email address. Sign in there, then start again.")
			return
		}
		s.errorPage(w, r, http.StatusUnauthorized, "Sign-in failed", p.Label()+" could not sign you in. Start again, and if it keeps happening, tell us.")
		return
	}
	if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		s.errorPage(w, r, http.StatusBadRequest, "Sign-in failed", "This sign-in was not started in this browser, or it took too long. Start again.")
		return
	}
	ls, err := s.store.TakeLoginState(r.Context(), state, s.now().Add(-loginTTL))
	if err != nil || ls.Provider != p.Name() {
		s.errorPage(w, r, http.StatusBadRequest, "Sign-in failed", "This sign-in has expired or was already used. Start again.")
		return
	}
	claims, err := p.Exchange(r.Context(), q.Get("code"), ls.Verifier, ls.Nonce, s.redirectURI(p.Name()))
	if err != nil {
		s.log.Warn("sign-in refused", "provider", p.Name(), "err", err)
		s.audit(r, 0, "signin.refused", p.Name(), err.Error())
		if errors.Is(err, auth.ErrEmailUnconfirmed) {
			s.errorPage(w, r, http.StatusForbidden, "Confirm your email address first", p.Label()+" has not confirmed the email address of your account there, so DRED cannot sign you in with it. Confirm it at "+p.Label()+", then start again. Nothing was created or linked here.")
			return
		}
		s.errorPage(w, r, http.StatusUnauthorized, "Sign-in failed", p.Label()+" did not confirm who you are. Start again.")
		return
	}
	if ls.LinkUserID != 0 {
		s.finishLink(w, r, p, ls, claims)
		return
	}
	u, err := s.userFor(r, p.Name(), claims)
	if err != nil {
		s.signinError(w, r, err)
		return
	}
	s.startSession(w, r, u, p.Name(), ls.ReturnTo)
}

func (s *Server) finishLink(w http.ResponseWriter, r *http.Request, p auth.Provider, ls catalog.LoginState, c auth.Claims) {
	v := viewerFrom(r)
	if v == nil || v.User.DisplayName == "" || v.User.ID != ls.LinkUserID {
		s.errorPage(w, r, http.StatusBadRequest, "Link failed", "You are no longer signed in as the account that asked for this link.")
		return
	}
	id := catalog.Identity{Provider: p.Name(), Subject: c.Subject, UserID: v.User.ID,
		Email: c.Email, EmailVerified: c.EmailVerified, CreatedAt: s.now()}
	err := s.store.LinkIdentity(r.Context(), id)
	var detail string
	_, github := p.(*auth.GitHub)
	if errors.Is(err, catalog.ErrConflict) && (c.EmailVerified || github) {
		var old int64
		old, err = s.store.LinkUnfinishedIdentity(r.Context(), id)
		detail = "unfinished signup " + itoa(old)
	}
	if errors.Is(err, catalog.ErrConflict) {
		s.errorPage(w, r, http.StatusConflict, "Already linked", "That "+p.Label()+" account already belongs to a DRED account. Accounts are never merged.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, v.User.ID, "identity.link", p.Name()+":"+c.Subject, detail)
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

type signinRefusal string

func (e signinRefusal) Error() string { return string(e) }

// userFor finds the account of (provider, subject) or makes one. Email is
// recorded, never used to find an account.
func (s *Server) userFor(r *http.Request, provider string, c auth.Claims) (catalog.User, error) {
	ctx := r.Context()
	u, err := s.store.UserByIdentity(ctx, provider, c.Subject)
	if errors.Is(err, catalog.ErrNotFound) {
		name := strings.TrimSpace(c.Name)
		if name == "" || len(name) > 64 {
			name = "" // the account chooses one before it goes on (name.go)
		}
		u, err = s.store.CreateUserWithIdentity(ctx, catalog.User{DisplayName: name, Email: c.Email, CreatedAt: s.now()},
			catalog.Identity{Provider: provider, Subject: c.Subject, Email: c.Email, EmailVerified: c.EmailVerified, CreatedAt: s.now()})
		if err != nil {
			return catalog.User{}, err
		}
		s.audit(r, u.ID, "account.create", provider+":"+c.Subject, "")
	} else if err != nil {
		return catalog.User{}, err
	}
	if u.Banned {
		return catalog.User{}, signinRefusal("This account is banned.")
	}
	// The address may have changed at the provider: mail goes to the one it
	// vouches for now. The audit log says that it changed, never the address.
	if c.EmailVerified && c.Email != "" {
		changed, err := s.store.UpdateIdentityEmail(ctx, provider, c.Subject, c.Email)
		if err != nil {
			return catalog.User{}, err
		}
		if changed {
			s.audit(r, u.ID, "identity.email", provider+":"+c.Subject, "")
		}
	}
	// Bootstrap administrators named in the configuration.
	for _, a := range s.cfg.Admins {
		if a == provider+":"+c.Subject {
			roles, err := s.store.Roles(ctx, u.ID)
			if err != nil {
				return catalog.User{}, err
			}
			if !catalog.HasRole(roles, catalog.RoleAdmin) {
				if err := s.store.GrantRole(ctx, u.ID, catalog.RoleAdmin, 0); err != nil {
					return catalog.User{}, err
				}
				s.audit(r, 0, "role.grant", "user:"+strconv.FormatInt(u.ID, 10), string(catalog.RoleAdmin)+" (from config admins)")
			}
		}
	}
	return u, nil
}

func (s *Server) signinError(w http.ResponseWriter, r *http.Request, err error) {
	var refusal signinRefusal
	if errors.As(err, &refusal) {
		s.errorPage(w, r, http.StatusForbidden, "Sign-in refused", string(refusal))
		return
	}
	s.serverError(w, r, err)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u catalog.User, provider, returnTo string) {
	raw := auth.RandomToken(32)
	now := s.now()
	pending, err := s.twoStepOn(r.Context(), u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ttl := sessionTTL
	if pending {
		ttl = pendingTTL
	}
	if err := s.store.CreateSession(r.Context(), catalog.Session{TokenHash: auth.HashToken(raw), UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(ttl), Pending: pending}); err != nil {
		s.serverError(w, r, err)
		return
	}
	if c, err := s.readCookie(r, sessionCookie); err == nil {
		s.store.DeleteSession(r.Context(), auth.HashToken(c.Value)) // no session fixation: always a fresh token
	}
	s.setCookie(w, sessionCookie, raw, "/", int(ttl.Seconds()), http.SameSiteLaxMode)
	if pending {
		s.audit(r, u.ID, "signin", provider, "waiting for the 2-step code")
		http.Redirect(w, r, "/signin/2fa?return="+url.QueryEscape(safeReturn(returnTo)), http.StatusSeeOther)
		return
	}
	s.audit(r, u.ID, "signin", provider, "")
	http.Redirect(w, r, safeReturn(returnTo), http.StatusSeeOther)
}

func (s *Server) signinLocal(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.LocalPasswords {
		s.notFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	name, pw := strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("password")
	ret := safeReturn(r.PostFormValue("return"))
	fail := func(msg string) {
		s.render(w, r, http.StatusUnauthorized, "signin", "Sign in", signinData{Return: ret, Local: true, Error: msg, Name: name})
	}
	if !s.authLimit.Allow("local:" + s.clientAddr(r)) {
		fail("Too many attempts from this address. Wait a minute.")
		return
	}
	hash, err := s.store.LocalPassword(r.Context(), name)
	if errors.Is(err, catalog.ErrNotFound) {
		auth.DummyCheck(pw)
		s.audit(r, 0, "signin.refused", config.LocalProvider+":"+name, "unknown name")
		fail("Wrong name or password.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !auth.CheckPassword(hash, pw) {
		s.audit(r, 0, "signin.refused", config.LocalProvider+":"+name, "wrong password")
		fail("Wrong name or password.")
		return
	}
	u, err := s.userFor(r, config.LocalProvider, auth.Claims{Subject: name, Name: name})
	if err != nil {
		s.signinError(w, r, err)
		return
	}
	s.startSession(w, r, u, config.LocalProvider, ret)
}

func (s *Server) signout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	v := viewerFrom(r)
	if v == nil {
		v = pendingFrom(r)
	}
	if v != nil {
		s.store.DeleteSession(r.Context(), v.TokenHash)
		s.audit(r, v.User.ID, "signout", "", "")
	}
	s.setCookie(w, sessionCookie, "", "/", -1, http.SameSiteLaxMode)
	if r.PostFormValue("switch") == "1" {
		http.Redirect(w, r, "/signin?return=/account", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type accountData struct {
	Drafts     []draftLink
	Identities []catalog.Identity
	Linkable   []auth.Provider
	TwoStepOn  bool
}

func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin?return=/account", http.StatusSeeOther)
		return
	}
	ids, err := s.store.Identities(r.Context(), v.User.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	have := map[string]bool{}
	for _, i := range ids {
		have[i.Provider] = true
	}
	var linkable []auth.Provider
	for _, p := range s.providers {
		if !have[p.Name()] {
			linkable = append(linkable, p)
		}
	}
	on, err := s.twoStepOn(r.Context(), v.User.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	drafts, err := s.ownedDrafts(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "account", "Account", accountData{Drafts: drafts, Identities: ids, Linkable: linkable, TwoStepOn: on})
}
