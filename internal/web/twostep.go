package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"dred/internal/auth"
	"dred/internal/catalog"
	"dred/internal/totp"
)

// 2-step verification (spec 3.1): an authenticator code after the provider's
// sign-in, for every account that has turned it on, and required of staff
// before they create projects or upload (publishing needs it).

const recoveryCount = 10

// pendingFrom is the account of a pending session, one that has passed the
// provider and waits for a 2-step code. It signs nobody in.
func pendingFrom(r *http.Request) *viewer {
	v, _ := r.Context().Value(pendingKey).(*viewer)
	return v
}

// checkSecondStep checks a 6-digit code, or failing that a recovery code, and
// spends it. It reports which was used ("code" or "recovery"), or "" if neither.
func (s *Server) checkSecondStep(ctx context.Context, ts catalog.TwoStep, input string) (string, error) {
	input = strings.TrimSpace(input)
	if step, ok := totp.Verify(ts.Secret, input, s.now(), ts.LastStep); ok {
		ok, err := s.store.UseTwoStepCode(ctx, ts.UserID, step)
		if err != nil || !ok {
			return "", err
		}
		return "code", nil
	}
	if len(input) < 10 {
		return "", nil
	}
	ok, err := s.store.UseRecoveryCode(ctx, ts.UserID, totp.HashRecovery(input))
	if err != nil || !ok {
		return "", err
	}
	return "recovery", nil
}

type twoStepSigninData struct {
	Return string
	Error  string
}

func (s *Server) twoStepPage(w http.ResponseWriter, r *http.Request) {
	if pendingFrom(r) == nil {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "signin_2fa", "2-step verification", twoStepSigninData{Return: safeReturn(r.URL.Query().Get("return"))})
}

func (s *Server) twoStepSignin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p := pendingFrom(r)
	if p == nil {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	}
	ret := safeReturn(r.PostFormValue("return"))
	fail := func(msg string) {
		s.render(w, r, http.StatusUnauthorized, "signin_2fa", "2-step verification", twoStepSigninData{Return: ret, Error: msg})
	}
	if !s.authLimit.Allow("2fa:" + s.clientAddr(r)) {
		fail("Too many attempts from this address. Wait a minute.")
		return
	}
	ts, err := s.store.TwoStep(r.Context(), p.User.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	used, err := s.checkSecondStep(r.Context(), ts, r.PostFormValue("code"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if used == "" {
		s.audit(r, p.User.ID, "signin.refused", "2-step", "wrong code")
		fail("That code is not right, or was already used. Try the next one.")
		return
	}
	// A fresh token for the full session; the pending one is dropped.
	raw := auth.RandomToken(32)
	now := s.now()
	if err := s.store.CreateSession(r.Context(), catalog.Session{TokenHash: auth.HashToken(raw), UserID: p.User.ID, CreatedAt: now, ExpiresAt: now.Add(sessionTTL)}); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.store.DeleteSession(r.Context(), p.TokenHash)
	s.setCookie(w, sessionCookie, raw, "/", int(sessionTTL.Seconds()), http.SameSiteLaxMode)
	s.audit(r, p.User.ID, "signin.2fa", used, "")
	http.Redirect(w, r, ret, http.StatusSeeOther)
}

type twoStepData struct {
	On           bool
	Secret       string
	Grouped      string       // the secret in groups of four, for typing
	URI          template.URL // otpauth://, which html/template would refuse; built here from our own values
	Since        string
	RecoveryLeft int
	Recovery     []string // shown once, right after 2-step is turned on
	Needed       bool     // sent here because staff pages need it
	Return       string
	Error        string
}

func (s *Server) twoStepData(r *http.Request, v *viewer) (twoStepData, error) {
	ts, err := s.store.BeginTwoStep(r.Context(), v.User.ID, totp.NewSecret(), s.now())
	if err != nil {
		return twoStepData{}, err
	}
	d := twoStepData{On: ts.On(), RecoveryLeft: ts.RecoveryLeft, Return: safeReturn(r.FormValue("return"))}
	if ts.On() {
		d.Since = ts.ConfirmedAt.UTC().Format("2006-01-02")
		return d, nil
	}
	d.Secret = ts.Secret
	var g []string
	for i := 0; i < len(ts.Secret); i += 4 {
		g = append(g, ts.Secret[i:min(i+4, len(ts.Secret))])
	}
	d.Grouped = strings.Join(g, " ")
	d.URI = template.URL(totp.URI(s.cfg.SiteName, v.User.DisplayName, ts.Secret))
	return d, nil
}

func (s *Server) accountTwoStep(w http.ResponseWriter, r *http.Request) {
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin?return=/account/2fa", http.StatusSeeOther)
		return
	}
	d, err := s.twoStepData(r, v)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Needed = r.URL.Query().Get("need") == "1"
	s.render(w, r, http.StatusOK, "account_2fa", "2-step verification", d)
}

func (s *Server) accountTwoStepPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin?return=/account/2fa", http.StatusSeeOther)
		return
	}
	d, err := s.twoStepData(r, v)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Return = safeReturn(r.PostFormValue("return"))
	fail := func(msg string) {
		d.Error = msg
		s.render(w, r, http.StatusUnprocessableEntity, "account_2fa", "2-step verification", d)
	}
	if !s.authLimit.Allow("2fa:" + s.clientAddr(r)) {
		fail("Too many attempts from this address. Wait a minute.")
		return
	}
	code := r.PostFormValue("code")
	switch r.PostFormValue("action") {
	case "on":
		if d.On {
			http.Redirect(w, r, "/account/2fa", http.StatusSeeOther)
			return
		}
		step, ok := totp.Verify(d.Secret, code, s.now(), 0)
		if !ok {
			fail("That code is not right. Check the account in your authenticator app and enter its latest six-digit code.")
			return
		}
		codes := totp.RecoveryCodes(recoveryCount)
		hashes := make([]string, len(codes))
		for i, c := range codes {
			hashes[i] = totp.HashRecovery(c)
		}
		if err := s.store.ConfirmTwoStep(r.Context(), v.User.ID, step, hashes, s.now()); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.audit(r, v.User.ID, "2fa.on", "user:"+strconv.FormatInt(v.User.ID, 10), "")
		d, err = s.twoStepData(r, v)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Recovery = codes
		d.Return = safeReturn(r.PostFormValue("return"))
		s.render(w, r, http.StatusOK, "account_2fa", "2-step verification", d)
	case "off":
		if !d.On {
			http.Redirect(w, r, "/account/2fa", http.StatusSeeOther)
			return
		}
		ts, err := s.store.TwoStep(r.Context(), v.User.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		used, err := s.checkSecondStep(r.Context(), ts, code)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if used == "" {
			fail("That code is not right, or was already used.")
			return
		}
		if err := s.store.DeleteTwoStep(r.Context(), v.User.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.audit(r, v.User.ID, "2fa.off", "user:"+strconv.FormatInt(v.User.ID, 10), used)
		http.Redirect(w, r, "/account/2fa", http.StatusSeeOther)
	default:
		s.errorPage(w, r, http.StatusBadRequest, "Unknown action", "Reload the page and try again.")
	}
}

// twoStepOn reports whether the account has 2-step verification turned on.
func (s *Server) twoStepOn(ctx context.Context, userID int64) (bool, error) {
	ts, err := s.store.TwoStep(ctx, userID)
	if errors.Is(err, catalog.ErrNotFound) {
		return false, nil
	}
	return ts.On(), err
}

// needTwoStep sends a staff member without 2-step verification to turn it on.
func (s *Server) needTwoStep(w http.ResponseWriter, r *http.Request) {
	ret := r.URL.RequestURI()
	if r.Method != http.MethodGet {
		ret = r.Header.Get("Referer")
		if u, err := url.Parse(ret); err == nil {
			ret = u.RequestURI()
		}
	}
	http.Redirect(w, r, "/account/2fa?need=1&return="+url.QueryEscape(safeReturn(ret)), http.StatusSeeOther)
}
