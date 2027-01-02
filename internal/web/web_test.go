package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"dred/internal/scan"
	"dred/internal/signing"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"dred/internal/addonzip"
	"dred/internal/auth"
	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/oidcstub"
	"dred/internal/ratelimit"
	"dred/internal/sqlitestore"
	"dred/internal/sqlstore"
	"dred/internal/totp"
)

type app struct {
	t     *testing.T
	srv   *httptest.Server
	store *sqlstore.Store
	blobs *blob.Store
	stub  *oidcstub.Provider // provider "stub"
	other *oidcstub.Provider // provider "other"
	cfg   config.Config
	srvr  *Server

	// The server's clock runs skew ahead of the wall clock; code moves it on a
	// step each time, so two sign-ins in a row never reuse a 2-step code.
	skew    atomic.Int64
	mu      sync.Mutex
	secrets map[string]string // 2-step keys by stub subject
}

func newStubServer(t *testing.T, users ...oidcstub.User) (*oidcstub.Provider, *httptest.Server) {
	p := &oidcstub.Provider{ClientID: "dred", ClientSecret: "s3cret", Users: users}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	p.Issuer = srv.URL
	return p, srv
}

func newApp(t *testing.T, tweak func(*config.Config)) *app {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := sqlitestore.Open(ctx, filepath.Join(dir, "dred.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	bs, err := blob.New(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	users := []oidcstub.User{
		{Subject: "staff-1", Name: "Kaihanga", Email: "same@example.org", EmailVerified: true},
		{Subject: "quiet-1", Email: "quiet@example.org", EmailVerified: true}, // a provider that hands over no name
		{Subject: "player-7", Name: "Player Seven", Email: "p7@example.org", EmailVerified: true},
	}
	stub, stubSrv := newStubServer(t, users...)
	other, otherSrv := newStubServer(t, oidcstub.User{Subject: "o-1", Name: "Kaihanga elsewhere", Email: "same@example.org", EmailVerified: true},
		oidcstub.User{Subject: "o-2", Name: "Someone", Email: "s@example.org", EmailVerified: true})

	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	cfg, err := config.Load("", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	cfg.BaseURL = srv.URL
	cfg.SiteName = "DRED"
	cfg.LocalPasswords = true
	cfg.Admins = []string{"stub:staff-1"}
	cfg.MaxUploadMB = 1
	cfg.Providers = []config.Provider{
		{Name: "stub", Label: "Stub", Type: "oidc", Issuer: stubSrv.URL, ClientID: "dred", ClientSecret: "s3cret"},
		{Name: "other", Label: "Other", Type: "oidc", Issuer: otherSrv.URL, ClientID: "dred", ClientSecret: "s3cret"},
	}
	if tweak != nil {
		tweak(&cfg)
	}
	providers := []auth.Provider{auth.NewOIDC(cfg.Providers[0], stubSrv.Client()), auth.NewOIDC(cfg.Providers[1], otherSrv.Client())}
	providers = append(providers, auth.New(cfg.Providers[2:])...)
	s, err := New(cfg, st, bs, providers, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.authLimit = ratelimit.New(6000, 1000) // tests sign in many times from one address
	a := &app{t: t, srv: srv, store: st, blobs: bs, stub: stub, other: other, cfg: cfg, secrets: map[string]string{}}
	s.now = a.now
	a.srvr = s
	h = s.Handler()
	return a
}

// browser is a client with cookies that does not follow redirects, so each
// hop can be checked.
type browser struct {
	t   *testing.T
	a   *app
	c   *http.Client
	jar *cookiejar.Jar
}

func (a *app) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: a.t, a: a, jar: jar, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) do(req *http.Request) (*http.Response, string) {
	b.t.Helper()
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func (b *browser) get(path string) (*http.Response, string) {
	b.t.Helper()
	u := path
	if strings.HasPrefix(path, "/") {
		u = b.a.srv.URL + path
	}
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	return b.do(req)
}

// follow GETs path and follows redirects, returning the final response.
func (b *browser) follow(path string) (*http.Response, string) {
	b.t.Helper()
	resp, body := b.get(path)
	for i := 0; i < 10 && resp.StatusCode >= 300 && resp.StatusCode < 400; i++ {
		loc, err := resp.Location()
		if err != nil {
			b.t.Fatal(err)
		}
		resp, body = b.get(loc.String())
	}
	return resp, body
}

func (b *browser) csrf() string {
	b.t.Helper()
	u, _ := url.Parse(b.a.srv.URL)
	for _, c := range b.jar.Cookies(u) {
		if c.Name == csrfCookie {
			return c.Value
		}
	}
	b.get("/signin") // sets the cookie
	for _, c := range b.jar.Cookies(u) {
		if c.Name == csrfCookie {
			return c.Value
		}
	}
	b.t.Fatal("no csrf cookie")
	return ""
}

func (b *browser) post(path string, vals url.Values) (*http.Response, string) {
	b.t.Helper()
	if vals.Get("csrf") == "" {
		vals.Set("csrf", b.csrf())
	}
	req, _ := http.NewRequest(http.MethodPost, b.a.srv.URL+path, strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

func (a *app) now() time.Time { return time.Now().Add(time.Duration(a.skew.Load())) }

// code moves the server's clock on one step and returns the 2-step code for key then.
func (a *app) code(key string) string {
	a.t.Helper()
	a.skew.Add(int64(totp.Period * time.Second))
	c, err := totp.Code(key, a.now())
	if err != nil {
		a.t.Fatal(err)
	}
	return c
}

var (
	secretRe = regexp.MustCompile(`data-secret="([A-Z2-7]+)"`)
	returnRe = regexp.MustCompile(`name="return" value="([^"]*)"`)
)

// signIn runs the whole OIDC sign-in as subject at the named stub, and the
// 2-step code after it when the account has turned 2-step on in this test.
func (b *browser) signIn(provider string, stub *oidcstub.Provider, subject string) (*http.Response, string) {
	b.t.Helper()
	stub.AutoLogin = subject
	resp, body := b.follow("/auth/" + provider + "/login")
	b.a.mu.Lock()
	key := b.a.secrets[subject]
	b.a.mu.Unlock()
	if key == "" || !strings.Contains(body, `id="two-step"`) {
		return resp, body
	}
	ret := "/"
	if m := returnRe.FindStringSubmatch(body); m != nil {
		ret = m[1]
	}
	resp, body = b.post("/signin/2fa", url.Values{"code": {b.a.code(key)}, "return": {ret}})
	if resp.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("2-step code refused: %d %s", resp.StatusCode, body)
	}
	loc, _ := resp.Location()
	return b.follow(loc.RequestURI())
}

// enrol turns 2-step verification on for the signed-in account (stub subject
// subject) and returns the recovery codes.
func (b *browser) enrol(subject string) []string {
	b.t.Helper()
	_, body := b.get("/account/2fa")
	m := secretRe.FindStringSubmatch(body)
	if m == nil {
		b.t.Fatalf("no 2-step key on the page: %s", body)
	}
	resp, body := b.post("/account/2fa", url.Values{"action": {"on"}, "code": {b.a.code(m[1])}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="recovery-codes"`) {
		b.t.Fatalf("turning 2-step on: %d %s", resp.StatusCode, body)
	}
	b.a.mu.Lock()
	b.a.secrets[subject] = m[1]
	b.a.mu.Unlock()
	var codes []string
	for _, m := range regexp.MustCompile(`<li>([a-z2-9]{5}-[a-z2-9]{5})</li>`).FindAllStringSubmatch(body, -1) {
		codes = append(codes, m[1])
	}
	return codes
}

// signInStaff signs in as staff-1, the configured admin, turning 2-step on the
// first time, as staff pages need it.
func (b *browser) signInStaff() (*http.Response, string) {
	b.t.Helper()
	resp, body := b.signIn("stub", b.a.stub, "staff-1")
	b.a.mu.Lock()
	on := b.a.secrets["staff-1"] != ""
	b.a.mu.Unlock()
	if !on {
		b.enrol("staff-1")
	}
	return resp, body
}

func (b *browser) viewer() *viewer {
	b.t.Helper()
	u, _ := url.Parse(b.a.srv.URL)
	for _, c := range b.jar.Cookies(u) {
		if c.Name == sessionCookie {
			s := &Server{store: b.a.store, now: time.Now}
			return s.loadViewer(context.Background(), auth.HashToken(c.Value))
		}
	}
	return nil
}

func TestOIDCSignIn(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	resp, body := b.signInStaff()
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Kaihanga") {
		t.Fatalf("after sign-in: %d", resp.StatusCode)
	}
	v := b.viewer()
	if v == nil || v.User.DisplayName != "Kaihanga" || !v.Admin || !v.Staff {
		t.Fatalf("viewer %+v: want Kaihanga with dred.admin from config", v)
	}
	// Signing in again finds the same account.
	b2 := a.browser()
	b2.signInStaff()
	if v2 := b2.viewer(); v2 == nil || v2.User.ID != v.User.ID {
		t.Fatalf("second sign-in made another account: %+v", v2)
	}
	// Same email at another provider: a separate account, never merged.
	b3 := a.browser()
	b3.signIn("other", a.other, "o-1")
	if v3 := b3.viewer(); v3 == nil || v3.User.ID == v.User.ID || v3.Staff {
		t.Fatalf("other provider with the same email: %+v", v3)
	}
	// A plain player is no staff.
	b4 := a.browser()
	b4.signIn("stub", a.stub, "player-7")
	if v4 := b4.viewer(); v4 == nil || v4.Staff || len(v4.Roles) != 0 {
		t.Fatalf("player: %+v", v4)
	}
	es, _ := a.store.AuditLog(context.Background(), 50, 0)
	actions := map[string]int{}
	for _, e := range es {
		actions[e.Action]++
	}
	if actions["signin"] != 4 || actions["account.create"] != 3 || actions["role.grant"] != 1 {
		t.Fatalf("audit actions %v", actions)
	}
}

func TestSignInRefusals(t *testing.T) {
	a := newApp(t, nil)
	tests := []struct {
		name string
		run  func(b *browser) (*http.Response, string)
		code int
	}{
		{"unknown provider", func(b *browser) (*http.Response, string) { return b.get("/auth/nope/login") }, http.StatusNotFound},
		{"callback without a started sign-in", func(b *browser) (*http.Response, string) {
			return b.get("/auth/stub/callback?code=x&state=y")
		}, http.StatusBadRequest},
		{"provider error", func(b *browser) (*http.Response, string) {
			return b.get("/auth/stub/callback?error=server_error")
		}, http.StatusUnauthorized},
		{"state from another browser", func(b *browser) (*http.Response, string) {
			// An attacker starts a sign-in and sends the victim the callback URL.
			attacker := b.a.browser()
			a.stub.AutoLogin = "player-7"
			resp, _ := attacker.get("/auth/stub/login")
			r2, _ := attacker.get(resp.Header.Get("Location"))
			return b.get(r2.Header.Get("Location"))
		}, http.StatusBadRequest},
		{"replayed callback", func(b *browser) (*http.Response, string) {
			first := b.a.browser()
			a.stub.AutoLogin = "player-7"
			resp, _ := first.get("/auth/stub/login")
			r2, _ := first.get(resp.Header.Get("Location"))
			cb := r2.Header.Get("Location")
			u, _ := url.Parse(cb)
			first.get(cb) // used once, by its own browser
			// Even with the login cookie in hand, the state is spent.
			base, _ := url.Parse(b.a.srv.URL + "/auth/")
			b.jar.SetCookies(base, []*http.Cookie{{Name: loginCookie, Value: u.Query().Get("state"), Path: "/auth/"}})
			return b.get(cb)
		}, http.StatusBadRequest},
		{"bad id token", func(b *browser) (*http.Response, string) {
			a.stub.Mutate = func(c *oidcstub.Claims) { c.Audience = []string{"someone-else"} }
			defer func() { a.stub.Mutate = nil }()
			return b.signIn("stub", a.stub, "player-7")
		}, http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := a.browser()
			resp, _ := tt.run(b)
			if resp.StatusCode != tt.code {
				t.Fatalf("status %d, want %d", resp.StatusCode, tt.code)
			}
			if b.viewer() != nil {
				t.Fatal("signed in anyway")
			}
		})
	}
}

// Pressing Cancel at the provider is a choice: a plain page, no account, nothing
// in the audit log, and the sign-in it ends cannot be finished afterwards.
func TestSignInCancelled(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	a.stub.AutoLogin = "player-7"
	resp, _ := b.get("/auth/stub/login")
	r2, _ := b.get(resp.Header.Get("Location"))
	finished := r2.Header.Get("Location") // where the provider would have sent them on
	u, _ := url.Parse(finished)
	state := u.Query().Get("state")
	if state == "" {
		t.Fatal("no state")
	}
	resp, body := b.get("/auth/stub/callback?error=access_denied&state=" + url.QueryEscape(state))
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Sign-in cancelled</h1>") || strings.Contains(body, "banner bad") || !strings.Contains(body, `href="/signin"`) {
		t.Fatalf("cancelled: %d\n%s", resp.StatusCode, body)
	}
	if b.viewer() != nil {
		t.Error("signed in anyway")
	}
	if _, err := a.store.UserByIdentity(context.Background(), "stub", "player-7"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("an account was made: %v", err)
	}
	if es, err := a.store.AuditLog(context.Background(), 10, 0); err != nil || len(es) != 0 {
		t.Errorf("audit log: %+v %v", es, err)
	}
	base, _ := url.Parse(a.srv.URL + "/auth/")
	b.jar.SetCookies(base, []*http.Cookie{{Name: loginCookie, Value: state, Path: "/auth/"}})
	if resp, _ := b.get(finished); resp.StatusCode != http.StatusBadRequest || b.viewer() != nil {
		t.Errorf("finishing a cancelled sign-in: %d", resp.StatusCode)
	}
	// Trying again works.
	if b.signIn("stub", a.stub, "player-7"); b.viewer() == nil {
		t.Error("cannot sign in after cancelling")
	}
}

// Only an ID token that says "email_verified": true signs anyone in: otherwise
// there is no account, no link and no session, also for an account that exists.
func TestUnconfirmedEmailRefused(t *testing.T) {
	a := newApp(t, nil)
	ctx := context.Background()
	old := a.browser()
	old.signIn("other", a.other, "o-1")
	if old.viewer() == nil {
		t.Fatal("setup: not signed in")
	}
	for name, v := range map[string]any{"false": false, "missing": nil, "text": "true", "number": 1} {
		t.Run(name, func(t *testing.T) {
			mutate := func(c *oidcstub.Claims) { c.EmailVerified = v }
			a.stub.Mutate, a.other.Mutate = mutate, mutate
			defer func() { a.stub.Mutate, a.other.Mutate = nil, nil }()

			b := a.browser()
			resp, body := b.signIn("stub", a.stub, "player-7")
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Confirm your email address first") || b.viewer() != nil {
				t.Fatalf("new account: %d", resp.StatusCode)
			}
			if _, err := a.store.UserByIdentity(ctx, "stub", "player-7"); !errors.Is(err, catalog.ErrNotFound) {
				t.Fatalf("an account was made: %v", err)
			}
			again := a.browser()
			if resp, _ := again.signIn("other", a.other, "o-1"); resp.StatusCode != http.StatusForbidden || again.viewer() != nil {
				t.Fatalf("existing account: %d", resp.StatusCode)
			}
			a.stub.AutoLogin = "player-7"
			if resp, _ := old.follow("/auth/stub/login?link=1"); resp.StatusCode != http.StatusForbidden {
				t.Fatalf("link: %d", resp.StatusCode)
			}
			if ids, err := a.store.Identities(ctx, old.viewer().User.ID); err != nil || len(ids) != 1 {
				t.Fatalf("identities after a refused link: %+v %v", ids, err)
			}
		})
	}
}

// An account is its provider and subject. The same subject at another provider
// is someone else, and a changed address is still the same person.
func TestAccountIsProviderAndSubject(t *testing.T) {
	a := newApp(t, nil)
	id := func(provider string, stub *oidcstub.Provider) int64 {
		t.Helper()
		b := a.browser()
		b.signIn(provider, stub, stub.Users[0].Subject)
		v := b.viewer()
		if v == nil {
			t.Fatalf("%s: not signed in", provider)
		}
		return v.User.ID
	}
	a.stub.Users = []oidcstub.User{{Subject: "same", Name: "One", Email: "one@example.org", EmailVerified: true}}
	a.other.Users = []oidcstub.User{{Subject: "same", Name: "Two", Email: "one@example.org", EmailVerified: true}}
	one, two := id("stub", a.stub), id("other", a.other)
	if one == two {
		t.Fatal("two providers' equal subjects reached one account")
	}
	a.stub.Users[0].Email = "moved@example.org"
	if got := id("stub", a.stub); got != one {
		t.Fatalf("after a change of address: account %d, want %d", got, one)
	}
	// Mail now goes to the new address; the other account keeps its own.
	if got := a.srvr.verifiedEmail(context.Background(), one); got != "moved@example.org" {
		t.Errorf("address after the change: %q", got)
	}
	if got := a.srvr.verifiedEmail(context.Background(), two); got != "one@example.org" {
		t.Errorf("the other account's address: %q", got)
	}
	changes := func() (n int) {
		es, err := a.store.AuditLog(context.Background(), 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			if e.Action == "identity.email" {
				n++
				if strings.Contains(fmt.Sprintf("%+v", e), "@") {
					t.Errorf("an address is in the audit log: %+v", e)
				}
			}
		}
		return n
	}
	id("stub", a.stub) // the same address again is no change
	if n := changes(); n != 1 {
		t.Errorf("%d changes of address in the audit log, want 1", n)
	}
	// An address nobody confirmed replaces nothing.
	a.stub.Users[0].Email, a.stub.Users[0].EmailVerified = "evil@example.org", false
	a.browser().signIn("stub", a.stub, "same")
	if got := a.srvr.verifiedEmail(context.Background(), one); got != "moved@example.org" {
		t.Errorf("address after a refused sign-in: %q", got)
	}
}

// What the provider wants from the person is said plainly.
func TestProviderNeedsInteraction(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	for _, e := range []string{"interaction_required", "login_required", "consent_required"} {
		resp, body := b.get("/auth/stub/callback?error=" + e)
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "One more step at Stub") || strings.Contains(body, e) {
			t.Errorf("%s: %d", e, resp.StatusCode)
		}
	}
}

func TestOpenRedirectRefused(t *testing.T) {
	for _, ret := range []string{"//evil.example/x", "https://evil.example", "/\\evil.example", "javascript:alert(1)"} {
		if got := safeReturn(ret); got != "/" {
			t.Errorf("safeReturn(%q) = %q, want /", ret, got)
		}
	}
	if got := safeReturn("/p/x?y=1"); got != "/p/x?y=1" {
		t.Errorf("local path changed: %q", got)
	}
	a := newApp(t, nil)
	b := a.browser()
	a.stub.AutoLogin = "player-7"
	resp, _ := b.get("/auth/stub/login?return=" + url.QueryEscape("//evil.example"))
	r2, _ := b.get(resp.Header.Get("Location"))
	r3, _ := b.get(r2.Header.Get("Location"))
	if loc := r3.Header.Get("Location"); loc != "/" {
		t.Fatalf("redirect after sign-in to %q", loc)
	}
}

func TestLinkIdentity(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	b.signIn("stub", a.stub, "player-7")
	me := b.viewer()
	a.other.AutoLogin = "o-2"
	resp, _ := b.follow("/auth/other/login?link=1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("link: %d", resp.StatusCode)
	}
	ids, _ := a.store.Identities(context.Background(), me.User.ID)
	if len(ids) != 2 {
		t.Fatalf("identities after link: %+v", ids)
	}
	// Signing in with the linked identity reaches the same account.
	b2 := a.browser()
	b2.signIn("other", a.other, "o-2")
	if v := b2.viewer(); v == nil || v.User.ID != me.User.ID {
		t.Fatalf("linked identity signs in as %+v", v)
	}
	// An identity that already has an account cannot be linked to another.
	b3 := a.browser()
	b3.signIn("other", a.other, "o-1")
	b4 := a.browser()
	b4.signInStaff()
	a.other.AutoLogin = "o-1"
	resp, _ = b4.follow("/auth/other/login?link=1")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("link of a taken identity: %d", resp.StatusCode)
	}
	// Linking needs a signed-in account.
	resp, _ = a.browser().get("/auth/other/login?link=1")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/signin" {
		t.Fatalf("anonymous link: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func addLocal(t *testing.T, a *app, name, pw string) catalog.User {
	t.Helper()
	ctx := context.Background()
	h, err := auth.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	u, err := a.store.CreateUserWithIdentity(ctx, catalog.User{DisplayName: name, CreatedAt: time.Now()}, catalog.Identity{Provider: "local", Subject: name, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetLocalPassword(ctx, name, h); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLocalPasswordSignIn(t *testing.T) {
	a := newApp(t, nil)
	u := addLocal(t, a, "kaihanga", "a long enough password")
	tests := []struct {
		name     string
		vals     url.Values
		code     int
		signedIn bool
	}{
		{"wrong password", url.Values{"name": {"kaihanga"}, "password": {"wrong password here"}}, http.StatusUnauthorized, false},
		{"unknown name", url.Values{"name": {"nobody"}, "password": {"a long enough password"}}, http.StatusUnauthorized, false},
		{"no csrf", url.Values{"name": {"kaihanga"}, "password": {"a long enough password"}, "csrf": {strings.Repeat("x", 43)}}, http.StatusForbidden, false},
		{"right", url.Values{"name": {"kaihanga"}, "password": {"a long enough password"}}, http.StatusSeeOther, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := a.browser()
			resp, _ := b.post("/signin/local", tt.vals)
			if resp.StatusCode != tt.code {
				t.Fatalf("status %d, want %d", resp.StatusCode, tt.code)
			}
			v := b.viewer()
			if (v != nil) != tt.signedIn || (v != nil && v.User.ID != u.ID) {
				t.Fatalf("viewer %+v, want signed in %v", v, tt.signedIn)
			}
		})
	}
	// Local passwords off: the form is gone.
	off := newApp(t, func(c *config.Config) { c.LocalPasswords = false })
	resp, _ := off.browser().post("/signin/local", url.Values{"name": {"x"}, "password": {"y"}})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("local sign-in when off: %d", resp.StatusCode)
	}
}

func TestSignOut(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	b.signIn("stub", a.stub, "player-7")
	if resp, _ := b.post("/signout", url.Values{"csrf": {"forged-forged-forged-forged-forged-forged"}}); resp.StatusCode != http.StatusForbidden || b.viewer() == nil {
		t.Fatalf("sign-out with a forged token: %d", resp.StatusCode)
	}
	if resp, _ := b.post("/signout", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-out: %d", resp.StatusCode)
	}
	if b.viewer() != nil {
		t.Fatal("still signed in")
	}
}

func TestStaffOnly(t *testing.T) {
	a := newApp(t, nil)
	staff, player, anon := a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	tests := []struct {
		name string
		b    *browser
		path string
		code int
	}{
		{"anonymous new project", anon, "/projects/new", http.StatusSeeOther},
		{"player new project", player, "/projects/new", http.StatusForbidden},
		{"staff new project", staff, "/projects/new", http.StatusOK},
		{"player audit", player, "/staff/audit", http.StatusForbidden},
		{"staff audit", staff, "/staff/audit", http.StatusOK},
	}
	for _, tt := range tests {
		resp, _ := tt.b.get(tt.path)
		if resp.StatusCode != tt.code {
			t.Errorf("%s: status %d, want %d", tt.name, resp.StatusCode, tt.code)
		}
	}
	resp, _ := player.post("/projects", url.Values{"id": {"x"}, "name": {"X"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("player create: %d", resp.StatusCode)
	}
}

func TestBetaFlag(t *testing.T) {
	b := newApp(t, nil).browser()
	for _, path := range []string{"/", "/projects", "/get"} {
		_, page := b.get(path)
		header, _, ok := strings.Cut(page, "</header>")
		if !ok || !strings.Contains(header, `<span class="beta-flag">BETA</span>`) {
			t.Errorf("%s: missing DRED beta flag in header", path)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	a := newApp(t, nil)
	resp, _ := a.browser().get("/")
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "X-Frame-Options"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("missing %s", h)
		}
	}
	// Scripts only from DRED itself, never inline.
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP %q", csp)
	}
	b := a.browser()
	b.signInStaff()
	if _, body := b.get("/projects/new"); !strings.Contains(body, `<script src="/static/newproject.js?v=2" defer></script>`) || strings.Contains(body, "<script>") {
		t.Errorf("new project page does not load its script, or has inline script")
	}
	if resp, body := b.get("/static/newproject.js"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "/projects/check") {
		t.Errorf("script: %d", resp.StatusCode)
	}
}

// --- Catalogue: projects, uploads, downloads, API ------------------------------

type zipEntry struct{ name, body string }

func addonZip(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	return addonZipMethod(t, zip.Deflate, entries...)
}

func addonZipMethod(t *testing.T, method uint16, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e.body))
	}
	zw.Close()
	return buf.Bytes()
}

func fieldKitZip(t *testing.T, version, channel string) []byte {
	return addonZip(t,
		zipEntry{"BezgelorFieldKit/toc.xml", `<Addon Name="BezgelorFieldKit" Version="` + version + `" APIVersion="16" Author="Bezgelor"/>`},
		zipEntry{"BezgelorFieldKit/dred.json", `{"id":"bezgelor-field-kit","version":"` + version + `","channel":"` + channel + `","license":"AGPL-3.0-only",
			"dependencies":[{"id":"gemini-lib","version":"2.3.0","type":"optional"}],"bezgelor":">= 1.2.0"}`},
		zipEntry{"BezgelorFieldKit/FieldKit.lua", "-- test"})
}

func (b *browser) upload(project string, data []byte, fields map[string]string) (*http.Response, string) {
	b.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if _, ok := fields["csrf"]; !ok {
		mw.WriteField("csrf", b.csrf())
	}
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	if data != nil {
		fw, _ := mw.CreateFormFile("file", "addon.zip")
		fw.Write(data)
	}
	mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.a.srv.URL+"/p/"+project+"/releases", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.do(req)
}

func createFieldKit(t *testing.T, b *browser, state string) {
	t.Helper()
	resp, body := b.post("/projects", url.Values{"id": {"bezgelor-field-kit"}, "name": {"Bezgelor Field Kit"}, "kind": {"addon"},
		"summary": {"Testing and bug reporting for Bezgelor servers."}, "description": {"First paragraph.\n\nSecond <b>paragraph</b>."},
		"license": {"AGPL-3.0-only"}, "categories": {"tools, testing"}, "state": {state}, "source_url": {"https://example.org/src"},
		"author": {"Bezgelor"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create project: %d\n%s", resp.StatusCode, body)
	}
}

func TestCreateProjectValidation(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	b.signInStaff()
	good := url.Values{"id": {"ok-id"}, "name": {"OK"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}}
	with := func(k, v string) url.Values {
		vals := url.Values{}
		for kk, vv := range good {
			vals[kk] = vv
		}
		vals.Set(k, v)
		return vals
	}
	tests := []struct {
		name string
		vals url.Values
		code int
		want string
	}{
		{"bad id", with("id", "Bad Id"), 422, "Id:"},
		{"module without bezgelor", with("kind", "module"), 422, "Bezgelor feature"},
		{"no licence", with("license", ""), 422, "Licence"},
		{"licence expression", with("license", "MIT OR Apache-2.0"), 303, ""},
		{"javascript link", with("source_url", "javascript:alert(1)"), 422, "Links"},
		{"bad category", with("categories", "Good, bad one"), 422, "Category"},
		{"bad state", with("state", "gone"), 422, "State"},
		{"author too long", with("author", strings.Repeat("a", 81)), 422, "Author"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.code == 303 {
				tt.vals.Set("id", "ok-"+string(rune('a'+i)))
				tt.vals.Set("name", "OK "+string(rune('a'+i)))
			}
			resp, body := b.post("/projects", tt.vals)
			if resp.StatusCode != tt.code || !strings.Contains(body, tt.want) {
				t.Fatalf("status %d, want %d with %q", resp.StatusCode, tt.code, tt.want)
			}
		})
	}
	b.post("/projects", good)
	if resp, body := b.post("/projects", with("name", "Other")); resp.StatusCode != 422 || !strings.Contains(body, "Id not available") {
		t.Fatalf("duplicate id: %d", resp.StatusCode)
	}
	dupName := with("id", "other-id")
	dupName.Set("name", " ok ")
	if resp, body := b.post("/projects", dupName); resp.StatusCode != 422 || !strings.Contains(body, "Name not available") {
		t.Fatalf("duplicate name: %d", resp.StatusCode)
	}
	// An empty id is made from the name.
	gen := with("id", "")
	gen.Set("name", "Made From Name")
	if resp, _ := b.post("/projects", gen); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/p/made-from-name" {
		t.Fatalf("generated id: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	gen.Set("name", "!!!")
	if resp, body := b.post("/projects", gen); resp.StatusCode != 422 || !strings.Contains(body, "Id:") {
		t.Fatalf("name with no letters: %d", resp.StatusCode)
	}
}

func TestProjectCheck(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	if resp, _ := b.get("/projects/check?name=x"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous check: %d", resp.StatusCode)
	}
	b.signInStaff()
	b.post("/projects", url.Values{"id": {"taken-id"}, "name": {"Taken Name"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"draft"}})
	type field struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	type check struct {
		ID        field  `json:"id"`
		Name      field  `json:"name"`
		Suggested string `json:"suggested_id"`
	}
	tests := []struct {
		query        string
		idOK, nameOK bool
		suggested    string
		idMsg, nmMsg string
	}{
		{"name=Fresh+Kit&id=fresh-kit", true, true, "fresh-kit", "", ""},
		{"name=taken++NAME&id=other", true, false, "taken-name", "", "Name not available"},
		{"name=Fresh&id=taken-id", false, true, "fresh", "Id not available", ""},
		{"name=Fresh&id=Bad+Id", false, true, "fresh", "lower case", ""},
		{"name=&id=", false, false, "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			var c check
			apiGet(t, b, "/projects/check?"+tt.query, http.StatusOK, &c)
			if c.ID.OK != tt.idOK || c.Name.OK != tt.nameOK || c.Suggested != tt.suggested ||
				!strings.Contains(c.ID.Message, tt.idMsg) || !strings.Contains(c.Name.Message, tt.nmMsg) {
				t.Fatalf("got %+v", c)
			}
		})
	}
}

func TestUploadDownloadAndAPI(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.Bezgelor.Enabled = true })
	staff := a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")

	data := fieldKitZip(t, "1.1.14", "release")
	resp, body := staff.upload("bezgelor-field-kit", data, map[string]string{"changelog": "Fixed the tracker.", "version": "1.1.14"})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/p/bezgelor-field-kit/v/1.1.14" {
		t.Fatalf("upload: %d %s\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	if resp, _ := staff.upload("bezgelor-field-kit", fieldKitZip(t, "1.2.0", "beta"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("beta upload: %d", resp.StatusCode)
	}
	for _, path := range []string{"/p/bezgelor-field-kit", "/p/bezgelor-field-kit/v/1.1.14"} {
		_, body := a.browser().get(path)
		if !strings.Contains(body, `data-copy-link="/p/bezgelor-field-kit/v/1.1.14"`) || !strings.Contains(body, `src="/static/copy-link.js`) || strings.Contains(body, `data-copy-link="/p/bezgelor-field-kit/v/1.1.14/download"`) {
			t.Errorf("missing version permalink on %s", path)
		}
		if path == "/p/bezgelor-field-kit" && !strings.Contains(body, `data-copy-link="/p/bezgelor-field-kit/v/1.2.0"`) {
			t.Error("missing beta permalink")
		}
	}
	sum := sha256.Sum256(data)
	wantSum := hex.EncodeToString(sum[:])

	refusals := []struct {
		name   string
		data   []byte
		fields map[string]string
		code   int
		want   string
	}{
		{"same version again", data, nil, http.StatusConflict, "already exists"},
		{"not a zip", []byte("plain text"), nil, http.StatusUnprocessableEntity, "not a zip"},
		{"other project's dred.json", addonZip(t, zipEntry{"Other/toc.xml", `<Addon Name="Other" Version="1.0.0" APIVersion="16"/>`},
			zipEntry{"Other/dred.json", `{"id":"other","version":"1.0.0"}`}), nil, http.StatusUnprocessableEntity, "dred.json says"},
		{"channel disagrees", fieldKitZip(t, "1.3.0", "beta"), map[string]string{"channel": "alpha"}, http.StatusUnprocessableEntity, "channel"},
		{"expected version differs", fieldKitZip(t, "1.4.0", "release"), map[string]string{"version": "1.4.1"}, http.StatusUnprocessableEntity, "toc.xml says"},
		{"no file", nil, nil, http.StatusUnprocessableEntity, "Choose a zip"},
		{"too large", bytes.Repeat([]byte("x"), 3<<19), nil, http.StatusRequestEntityTooLarge, "larger than 1 MB"},
		{"forged csrf", fieldKitZip(t, "1.5.0", "release"), map[string]string{"csrf": strings.Repeat("f", 43)}, http.StatusForbidden, "Form expired"},
	}
	for _, tt := range refusals {
		t.Run("refuse "+tt.name, func(t *testing.T) {
			resp, body := staff.upload("bezgelor-field-kit", tt.data, tt.fields)
			if resp.StatusCode != tt.code || !strings.Contains(body, tt.want) {
				t.Fatalf("status %d, want %d with %q", resp.StatusCode, tt.code, tt.want)
			}
		})
	}

	anon := a.browser()
	// Pages.
	pages := []struct {
		path string
		want []string
	}{
		{"/", []string{"Bezgelor Field Kit", "Recently updated", "by Bezgelor", "Wildstar Addons &amp; Mods</h1>", "1 project<", "Most downloaded", `class="tile"`, "/static/home.js"}},
		{"/projects?q=field", []string{"1 found", "Bezgelor Field Kit"}},
		{"/projects?q=nothing-like-this", []string{"No project matches"}},
		{"/projects?channel=beta&api=16", []string{"1 found"}},
		{"/p/bezgelor-field-kit", []string{`id="versions"`, "by Bezgelor", "Owners", "Kaihanga", "Download 1.1.14", "1.2.0", "beta", "First paragraph.", "Second &lt;b&gt;paragraph&lt;/b&gt;.", "gemini-lib", "&gt;= 1.2.0"}},
		{"/p/bezgelor-field-kit/v/1.1.14", []string{`<a href="/p/bezgelor-field-kit#versions">versions</a>`, "Fixed the tracker.", wantSum, "BezgelorFieldKit-1.1.14.zip"}},
		{"/u/1", []string{"Kaihanga", "Bezgelor Field Kit"}},
		{"/signin", []string{"Sign in with Stub", "Sign in with Other", "DRED password"}},
	}
	for _, p := range pages {
		resp, body := anon.get(p.path)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", p.path, resp.StatusCode)
			continue
		}
		for _, w := range p.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q", p.path, w)
			}
		}
	}
	if _, body := staff.get("/staff/audit"); !strings.Contains(body, `<a href="/u/1">Kaihanga</a>`) {
		t.Errorf("audit log does not name the actor")
	}
	if _, body := staff.get("/projects/new"); !strings.Contains(body, `<aside class="help"`) || !strings.Contains(body, "What happens next") {
		t.Errorf("new project page has no help panel")
	}
	for _, p := range []string{"/p/nope", "/p/bezgelor-field-kit/v/9.9.9", "/p/bezgelor-field-kit/v/latest", "/u/999", "/nowhere"} {
		if resp, _ := anon.get(p); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", p, resp.StatusCode)
		}
	}

	// Download: the right bytes, the checksum header, counted once per GET.
	for i := 0; i < 2; i++ {
		resp, body := anon.get("/p/bezgelor-field-kit/v/1.1.14/download")
		if resp.StatusCode != http.StatusOK || body != string(data) || resp.Header.Get("X-Checksum-Sha256") != wantSum ||
			!strings.Contains(resp.Header.Get("Content-Disposition"), "BezgelorFieldKit-1.1.14.zip") {
			t.Fatalf("download: %d %s", resp.StatusCode, resp.Header.Get("X-Checksum-Sha256"))
		}
	}
	req, _ := http.NewRequest(http.MethodGet, a.srv.URL+"/p/bezgelor-field-kit/v/1.1.14/download", nil)
	req.Header.Set("Range", "bytes=0-9")
	if resp, body := anon.do(req); resp.StatusCode != http.StatusPartialContent || len(body) != 10 {
		t.Fatalf("range download: %d, %d bytes", resp.StatusCode, len(body))
	}

	req, _ = http.NewRequest(http.MethodHead, a.srv.URL+"/p/bezgelor-field-kit/v/1.1.14/download", nil)
	if resp, _ := anon.do(req); resp.StatusCode != http.StatusOK || resp.Header.Get("X-Checksum-Sha256") != wantSum {
		t.Fatalf("HEAD download: %d", resp.StatusCode)
	}

	// API: two GETs counted; the range request and the HEAD were not.
	var list struct {
		Projects []apiProject `json:"projects"`
		Total    int          `json:"total"`
	}
	apiGet(t, anon, "/api/v1/projects?q=field", http.StatusOK, &list)
	if list.Total != 1 || list.Projects[0].ID != "bezgelor-field-kit" || list.Projects[0].Downloads != 2 || list.Projects[0].Description != "" {
		t.Fatalf("api list: %+v", list)
	}
	if l := list.Projects[0].Latest; len(l) != 2 || l["release"] != "1.1.14" || l["beta"] != "1.2.0" {
		t.Errorf("api list: latest versions %v", l)
	}
	var proj apiProject
	apiGet(t, anon, "/api/v1/projects/bezgelor-field-kit", http.StatusOK, &proj)
	if proj.Author != "Bezgelor" || proj.Latest["release"] != "1.1.14" || proj.Latest["beta"] != "1.2.0" || proj.License != "AGPL-3.0-only" || len(proj.Categories) != 2 || proj.Description == "" {
		t.Fatalf("api project: %+v", proj)
	}
	var rels struct {
		Releases []apiRelease `json:"releases"`
	}
	apiGet(t, anon, "/api/v1/projects/bezgelor-field-kit/releases", http.StatusOK, &rels)
	if len(rels.Releases) != 2 || rels.Releases[0].Version != "1.2.0" {
		t.Fatalf("api releases: %+v", rels)
	}
	var rel apiRelease
	apiGet(t, anon, "/api/v1/projects/bezgelor-field-kit/releases/1.1.14", http.StatusOK, &rel)
	if rel.File == nil || rel.File.SHA256 != wantSum || rel.File.Size != int64(len(data)) || rel.Downloads != 2 || rel.Bezgelor != ">= 1.2.0" ||
		len(rel.Dependencies) != 1 || rel.Dependencies[0].Type != catalog.DepOptional || len(rel.APIVersions) != 1 || rel.APIVersions[0] != 16 {
		t.Fatalf("api release: %+v", rel)
	}
	for _, p := range []string{"/api/v1/projects/nope", "/api/v1/projects/bezgelor-field-kit/releases/0.0.1", "/api/v1/nothing"} {
		var e map[string]string
		apiGet(t, anon, p, http.StatusNotFound, &e)
		if e["error"] == "" {
			t.Errorf("%s: no error field", p)
		}
	}

	// The audit log holds the upload.
	es, _ := a.store.AuditLog(context.Background(), 50, 0)
	found := false
	for _, e := range es {
		if e.Action == "release.publish" && e.Target == "project:bezgelor-field-kit@1.1.14" && strings.Contains(e.Detail, wantSum) {
			found = true
		}
	}
	if !found {
		t.Error("no audit entry for the upload")
	}
}

func apiGet(t *testing.T, b *browser, path string, code int, v any) {
	t.Helper()
	resp, body := b.get(path)
	if resp.StatusCode != code {
		t.Fatalf("%s: status %d, want %d", path, resp.StatusCode, code)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("%s: content type %s", path, resp.Header.Get("Content-Type"))
	}
	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, body)
	}
}

func TestHiddenAndWithdrawn(t *testing.T) {
	a := newApp(t, nil)
	staff := a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "draft")
	if resp, _ := staff.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", "release"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	// A withdrawn release, as moderation will make them in phase 1b.
	ctx := context.Background()
	v, _ := catalog.ParseVersion("1.1.13")
	a.store.CreateRelease(ctx, catalog.Release{ProjectID: "bezgelor-field-kit", Version: v, Channel: catalog.ChannelRelease, APIVersions: []int{16},
		FileSHA256: strings.Repeat("0", 64), FileSize: 1, FileName: "x.zip", State: catalog.ReleaseWithdrawn, WithdrawnReason: "broke the tracker",
		UploadedBy: 1, CreatedAt: time.Now(), PublishedAt: time.Now()})

	anon := a.browser()
	tests := []struct {
		b    *browser
		path string
		code int
	}{
		{anon, "/p/bezgelor-field-kit", http.StatusNotFound},
		{anon, "/api/v1/projects/bezgelor-field-kit", http.StatusNotFound},
		{anon, "/p/bezgelor-field-kit/v/1.1.14/download", http.StatusNotFound},
		{staff, "/p/bezgelor-field-kit", http.StatusOK},
		{staff, "/p/bezgelor-field-kit/v/1.1.13", http.StatusOK},
		{staff, "/p/bezgelor-field-kit/v/1.1.13/download", http.StatusGone},
	}
	for _, tt := range tests {
		if resp, _ := tt.b.get(tt.path); resp.StatusCode != tt.code {
			t.Errorf("%s: status %d, want %d", tt.path, resp.StatusCode, tt.code)
		}
	}
	if _, body := anon.get("/projects?q=field"); !strings.Contains(body, "0 found") {
		t.Error("a draft shows in public search")
	}
	if _, body := staff.get("/p/bezgelor-field-kit/v/1.1.13"); !strings.Contains(body, "broke the tracker") {
		t.Error("withdrawn reason not shown")
	}
}

func TestAPIRateLimit(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.RatePerMinute = 1 }) // burst floor of 10
	b := a.browser()
	codes := map[int]int{}
	for i := 0; i < 12; i++ {
		resp, _ := b.get("/api/v1/projects")
		codes[resp.StatusCode]++
	}
	if codes[http.StatusOK] != 10 || codes[http.StatusTooManyRequests] != 2 {
		t.Fatalf("status counts %v", codes)
	}
	// Pages are not limited.
	if resp, _ := b.get("/"); resp.StatusCode != http.StatusOK {
		t.Fatalf("home after API limit: %d", resp.StatusCode)
	}
}

func TestClientAddr(t *testing.T) {
	tests := []struct {
		trust bool
		xff   string
		want  string
	}{
		{false, "203.0.113.9", "192.0.2.1"},
		{true, "203.0.113.9", "203.0.113.9"},
		{true, "198.51.100.1, 203.0.113.9", "203.0.113.9"}, // the hop the proxy added
		{true, "not-an-ip", "192.0.2.1"},
	}
	for _, tt := range tests {
		s := &Server{cfg: config.Config{TrustProxy: tt.trust}}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "192.0.2.1:5555"
		r.Header.Set("X-Forwarded-For", tt.xff)
		if got := s.clientAddr(r); got != tt.want {
			t.Errorf("trust=%v xff=%q: %s, want %s", tt.trust, tt.xff, got, tt.want)
		}
	}
}

func TestTwoStep(t *testing.T) {
	a := newApp(t, nil)
	staff := a.browser()
	staff.signIn("stub", a.stub, "staff-1")

	// Staff without 2-step are sent to turn it on, and come back after.
	resp, _ := staff.get("/projects/new")
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || loc != "/account/2fa?need=1&return=%2Fprojects%2Fnew" {
		t.Fatalf("staff page without 2-step: %d %q", resp.StatusCode, loc)
	}
	if _, body := staff.get("/account"); !strings.Contains(body, "Off. <a href=\"/account/2fa\">Turn it on</a>: staff pages need it.") {
		t.Fatalf("account page: %s", body)
	}
	_, body := staff.get("/account/2fa?need=1&return=%2Fprojects%2Fnew")
	m := secretRe.FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, "Staff pages need 2-step verification") || !strings.Contains(body, `href="otpauth://totp/DRED:Kaihanga?`) {
		t.Fatalf("enrolment page: %s", body)
	}
	key := m[1]
	groups := regexp.MustCompile(`<span>([A-Z2-7]{4})</span>`).FindAllStringSubmatch(body, -1)
	var displayed strings.Builder
	for _, g := range groups {
		displayed.WriteString(g[1])
	}
	if displayed.String() != key || !strings.Contains(body, "never uses 0 or 1") ||
		!strings.Contains(body, "/static/setup-key.js") {
		t.Fatal("show the setup key in groups of four with a character hint and copy control")
	}
	if _, again := staff.get("/account/2fa"); !strings.Contains(again, key) {
		t.Fatal("reloading the enrolment page changed the key")
	}
	if resp, body := staff.post("/account/2fa", url.Values{"action": {"on"}, "code": {"000000"}}); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "not right") {
		t.Fatalf("wrong first code: %d", resp.StatusCode)
	}
	resp, body = staff.post("/account/2fa", url.Values{"action": {"on"}, "code": {a.code(key)}, "return": {"/projects/new"}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "2-step verification is on.") || !strings.Contains(body, `href="/projects/new"`) {
		t.Fatalf("turning on: %d %s", resp.StatusCode, body)
	}
	var recovery []string
	for _, m := range regexp.MustCompile(`<li>([a-z2-9]{5}-[a-z2-9]{5})</li>`).FindAllStringSubmatch(body, -1) {
		recovery = append(recovery, m[1])
	}
	if len(recovery) != 10 {
		t.Fatalf("%d recovery codes", len(recovery))
	}
	a.secrets["staff-1"] = key
	if resp, _ := staff.get("/projects/new"); resp.StatusCode != http.StatusOK {
		t.Fatalf("staff page with 2-step on: %d", resp.StatusCode)
	}
	if _, body := staff.get("/account/2fa"); !strings.Contains(body, "10 recovery codes left") || strings.Contains(body, key) || strings.Contains(body, "setup-key.js") {
		t.Fatal("the key is still shown once 2-step is on, or the count is wrong")
	}

	// A new sign-in waits for the code: until then it signs nobody in.
	b := a.browser()
	a.stub.AutoLogin = "staff-1"
	resp, body = b.follow("/auth/stub/login?return=/staff/audit")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="two-step"`) || !strings.Contains(body, `name="return" value="/staff/audit"`) {
		t.Fatalf("sign-in did not stop at the 2-step page: %d", resp.StatusCode)
	}
	for _, path := range []string{"/account", "/staff/audit"} {
		if resp, _ := b.get(path); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/signin") {
			t.Fatalf("%s with a pending session: %d %s", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	ts, err := a.store.TwoStep(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	used, _ := totp.Code(key, time.Unix(ts.LastStep*totp.Period, 0)) // the code that turned 2-step on
	for _, code := range []string{"123456", used} {
		if resp, body := b.post("/signin/2fa", url.Values{"code": {code}, "return": {"/staff/audit"}}); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "already used") {
			t.Fatalf("code %s: %d", code, resp.StatusCode)
		}
	}
	pendingCookie := b.cookie(sessionCookie)
	resp, _ = b.post("/signin/2fa", url.Values{"code": {a.code(key)}, "return": {"/staff/audit"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/staff/audit" {
		t.Fatalf("right code: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if c := b.cookie(sessionCookie); c == "" || c == pendingCookie {
		t.Fatal("the session token was not replaced after the second step")
	}
	if resp, _ := b.get("/staff/audit"); resp.StatusCode != http.StatusOK {
		t.Fatalf("staff page after the second step: %d", resp.StatusCode)
	}
	if _, body := b.get("/staff/audit"); !strings.Contains(body, "signin.2fa") || !strings.Contains(body, "signin.refused") || !strings.Contains(body, "2fa.on") {
		t.Fatal("audit log is missing the 2-step entries")
	}

	// A recovery code works once.
	for i, want := range []int{http.StatusSeeOther, http.StatusUnauthorized} {
		c := a.browser()
		a.stub.AutoLogin = "staff-1"
		c.follow("/auth/stub/login")
		if resp, _ := c.post("/signin/2fa", url.Values{"code": {strings.ToUpper(recovery[3])}}); resp.StatusCode != want {
			t.Fatalf("recovery code, use %d: %d", i+1, resp.StatusCode)
		}
	}
	if _, body := staff.get("/account/2fa"); !strings.Contains(body, "9 recovery codes left") {
		t.Fatal("spent recovery code still counted")
	}

	// Cancel from the code page signs the pending session out.
	c := a.browser()
	a.stub.AutoLogin = "staff-1"
	c.follow("/auth/stub/login")
	pending := c.cookie(sessionCookie)
	if resp, _ := c.post("/signout", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-out from the code page: %d", resp.StatusCode)
	}
	if _, err := a.store.Session(context.Background(), auth.HashToken(pending), time.Now()); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("pending session outlived sign-out: %v", err)
	}

	// Turning it off needs a code; then staff pages ask again.
	if resp, _ := staff.post("/account/2fa", url.Values{"action": {"off"}, "code": {"111111"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("off with a wrong code: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/account/2fa", url.Values{"action": {"off"}, "code": {a.code(key)}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("off: %d", resp.StatusCode)
	}
	if resp, _ := staff.get("/projects/new"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("staff page after turning 2-step off: %d", resp.StatusCode)
	}
	if _, body := staff.get("/account/2fa"); strings.Contains(body, key) {
		t.Fatal("turning 2-step on again offers the old key")
	}

	// Accounts without 2-step sign in in one step, as before.
	p := a.browser()
	if _, body := p.signIn("stub", a.stub, "player-7"); !strings.Contains(body, "Player Seven") {
		t.Fatal("player sign-in")
	}
}

// cookie is the value of the named cookie for the app, or "".
func (b *browser) cookie(name string) string {
	u, _ := url.Parse(b.a.srv.URL)
	for _, c := range b.jar.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

// fakeGitHub serves releases of kai/kit, and the zips they point at.
func fakeGitHub(t *testing.T, zips map[string][]byte) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/kai/kit/releases" {
			fmt.Fprintf(w, `[
			 {"id": 6, "tag_name": "v2.0.0", "html_url": "https://github.com/kai/kit/releases/tag/v2.0.0", "published_at": "2026-12-06T00:00:00Z",
			  "assets": [{"id": 60, "name": "kit-2.0.0.zip", "size": %[2]d, "browser_download_url": "%[1]s/dl/2.0.0"}]},
			 {"id": 5, "tag_name": "nightly", "html_url": "https://github.com/kai/kit/releases/tag/nightly", "assets": []},
			 {"id": 4, "tag_name": "v1.3.0", "html_url": "https://github.com/kai/kit/releases/tag/v1.3.0", "assets": [{"id": 40, "name": "notes.txt", "size": 1, "browser_download_url": "%[1]s/dl/x"}]},
			 {"id": 3, "tag_name": "v1.2.0", "prerelease": true, "body": "Beta notes.", "html_url": "https://github.com/kai/kit/releases/tag/v1.2.0", "published_at": "2026-12-03T00:00:00Z",
			  "assets": [{"id": 30, "name": "kit-1.2.0.zip", "size": %[3]d, "browser_download_url": "%[1]s/dl/1.2.0"}]},
			 {"id": 2, "tag_name": "v1.1.14", "body": "Fixed the tracker.", "html_url": "https://github.com/kai/kit/releases/tag/v1.1.14", "published_at": "2026-12-01T00:00:00Z",
			  "assets": [{"id": 20, "name": "kit-1.1.14.zip", "size": %[4]d, "browser_download_url": "%[1]s/dl/1.1.14"}]}]`,
				srv.URL, len(zips["2.0.0"]), len(zips["1.2.0"]), len(zips["1.1.14"]))
			return
		}
		if data, ok := zips[strings.TrimPrefix(r.URL.Path, "/dl/")]; ok {
			w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGitHubImport(t *testing.T) {
	zips := map[string][]byte{
		"1.1.14": fieldKitZip(t, "1.1.14", ""),
		"1.2.0":  fieldKitZip(t, "1.2.0", ""),
		"2.0.0":  fieldKitZip(t, "2.0.1", ""), // the zip disagrees with its tag
	}
	gh := fakeGitHub(t, zips)
	var mu sync.Mutex
	var posts []string
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		posts = append(posts, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(discord.Close)
	a := newApp(t, func(c *config.Config) {
		c.GitHub.API = gh.URL
		c.Announce.DiscordWebhook = discord.URL + "/api/webhooks/1/s"
	})
	staff := a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")

	// Not linked yet: the page offers the link form only.
	if resp, body := staff.get("/p/bezgelor-field-kit/import"); resp.StatusCode != http.StatusOK || strings.Contains(body, `id="gh-releases"`) {
		t.Fatalf("import page before linking: %d", resp.StatusCode)
	}
	for _, bad := range []string{"https://gitlab.com/kai/kit", "kai/kit", "https://github.com/kai"} {
		if resp, body := staff.post("/p/bezgelor-field-kit/repo", url.Values{"repo": {bad}}); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "want a GitHub repository") {
			t.Fatalf("linking %q: %d", bad, resp.StatusCode)
		}
	}
	if resp, _ := staff.post("/p/bezgelor-field-kit/repo", url.Values{"repo": {"https://github.com/kai/kit.git"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("link: %d", resp.StatusCode)
	}
	p, _ := a.store.Project(context.Background(), "bezgelor-field-kit")
	if p.Repo != "https://github.com/kai/kit" {
		t.Fatalf("stored repo %q", p.Repo)
	}

	_, body := staff.get("/p/bezgelor-field-kit/import")
	for _, want := range []string{"Releases on kai/kit", "Import kit-1.1.14.zip", "Import kit-1.2.0.zip", "no zip attached", "tag is not a version", "Import kit-2.0.0.zip"} {
		if !strings.Contains(body, want) {
			t.Fatalf("import page lacks %q:\n%s", want, body)
		}
	}

	imp := func(tag, asset string) (*http.Response, string) {
		return staff.post("/p/bezgelor-field-kit/import", url.Values{"tag": {tag}, "asset": {asset}})
	}
	resp, body := imp("v1.1.14", "20")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/p/bezgelor-field-kit/v/1.1.14" {
		t.Fatalf("import 1.1.14: %d %s", resp.StatusCode, body)
	}
	if resp, _ := imp("v1.2.0", "30"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("import 1.2.0: %d", resp.StatusCode)
	}
	v, _ := catalog.ParseVersion("1.1.14")
	rel, err := a.store.Release(context.Background(), "bezgelor-field-kit", v)
	sum := sha256.Sum256(zips["1.1.14"])
	if err != nil || rel.Channel != catalog.ChannelRelease || rel.Changelog != "Fixed the tracker." || rel.SourceURL != "https://github.com/kai/kit/releases/tag/v1.1.14" || rel.FileSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("imported release: %+v, %v", rel, err)
	}
	v, _ = catalog.ParseVersion("1.2.0")
	if rel, _ := a.store.Release(context.Background(), "bezgelor-field-kit", v); rel.Channel != catalog.ChannelBeta {
		t.Fatalf("a pre-release came in on %s, want beta", rel.Channel)
	}

	for _, tt := range []struct {
		tag, asset string
		code       int
		want       string
	}{
		{"v1.1.14", "20", http.StatusConflict, "already exists"},
		{"v2.0.0", "60", http.StatusUnprocessableEntity, "The tag v2.0.0 says version 2.0.0 but toc.xml says 2.0.1"},
		{"v1.3.0", "40", http.StatusNotFound, "no such zip"},
		{"v9.9.9", "1", http.StatusNotFound, "no published release tagged"},
		{"v1.2.0", "20", http.StatusNotFound, "no such zip"},
	} {
		if resp, body := imp(tt.tag, tt.asset); resp.StatusCode != tt.code || !strings.Contains(body, tt.want) {
			t.Fatalf("import %s/%s: %d, want %d with %q", tt.tag, tt.asset, resp.StatusCode, tt.code, tt.want)
		}
	}

	_, body = staff.get("/p/bezgelor-field-kit/import")
	if strings.Count(body, `<span class="chip t-ok">imported</span>`) != 2 {
		t.Fatal("imported releases not marked")
	}
	_, body = staff.get("/p/bezgelor-field-kit")
	if !strings.Contains(body, `href="https://github.com/kai/kit" rel="nofollow noopener">kai/kit</a>`) || !strings.Contains(body, "https://github.com/kai/kit/issues") {
		t.Fatalf("project page lacks the GitHub links")
	}
	if _, body := staff.get("/p/bezgelor-field-kit/v/1.1.14"); !strings.Contains(body, `href="https://github.com/kai/kit/releases/tag/v1.1.14"`) {
		t.Fatal("release page lacks its GitHub source")
	}
	var api struct {
		SourceURL string `json:"source_url"`
	}
	apiGet(t, staff, "/api/v1/projects/bezgelor-field-kit/releases/1.1.14", http.StatusOK, &api)
	if api.SourceURL != "https://github.com/kai/kit/releases/tag/v1.1.14" {
		t.Fatalf("API source_url %q", api.SourceURL)
	}
	if _, body := staff.get("/staff/audit"); !strings.Contains(body, "release.import") || !strings.Contains(body, "project.repo") {
		t.Fatal("audit lacks the link and the import")
	}

	// Each published release of a listed project is announced once, without mentions.
	a.srvr.Wait()
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(posts, "\n") // sent in the background, so in either order
	if len(posts) != 2 || !strings.Contains(all, `**Bezgelor Field Kit** 1.1.14 is out: `+a.srv.URL+`/p/bezgelor-field-kit/v/1.1.14`) ||
		!strings.Contains(all, "1.2.0 is out (beta)") || strings.Count(all, `"allowed_mentions":{"parse":[]}`) != 2 {
		t.Fatalf("announcements: %q", posts)
	}

	// Unlinking keeps the imported releases.
	if resp, _ := staff.post("/p/bezgelor-field-kit/repo", url.Values{"repo": {""}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("unlink: %d", resp.StatusCode)
	}
	if rs, _ := a.store.Releases(context.Background(), "bezgelor-field-kit", true); len(rs) != 2 {
		t.Fatalf("%d releases after unlinking", len(rs))
	}
}

func TestNoAnnouncementForDrafts(t *testing.T) {
	hits := atomic.Int64{}
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	t.Cleanup(discord.Close)
	a := newApp(t, func(c *config.Config) { c.Announce.DiscordWebhook = discord.URL })
	staff := a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "draft")
	if resp, _ := staff.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", "release"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	a.srvr.Wait()
	if hits.Load() != 0 {
		t.Fatal("a draft project's release was announced")
	}
}

func TestGitHubWebhook(t *testing.T) {
	zips := map[string][]byte{"1.1.14": fieldKitZip(t, "1.1.14", ""), "2.0.0": fieldKitZip(t, "2.0.1", "")}
	gh := fakeGitHub(t, zips)
	a := newApp(t, func(c *config.Config) { c.GitHub.API = gh.URL })
	staff := a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")
	ctx := context.Background()

	if resp, _ := staff.post("/p/bezgelor-field-kit/hook", url.Values{"action": {"create"}}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("a webhook before linking a repository: %d", resp.StatusCode)
	}
	staff.post("/p/bezgelor-field-kit/repo", url.Values{"repo": {"https://github.com/kai/kit"}})
	if resp, _ := staff.post("/p/bezgelor-field-kit/hook", url.Values{"action": {"create"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("set up: %d", resp.StatusCode)
	}
	_, body := staff.get("/p/bezgelor-field-kit/import")
	m := regexp.MustCompile(`id="hook-secret">([^<]+)<`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, a.srv.URL+"/hooks/github/bezgelor-field-kit") || !strings.Contains(body, "imported as Kaihanga") {
		t.Fatalf("webhook section: %s", body)
	}
	secret := m[1]

	deliver := func(project, event, secret string, payload any) (int, hookReply) {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/hooks/github/"+project, bytes.NewReader(b))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("Content-Type", "application/json")
		if secret != "" {
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write(b)
			req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var h hookReply
		json.NewDecoder(resp.Body).Decode(&h)
		return resp.StatusCode, h
	}
	asset := func(id int, name, version string) map[string]any {
		return map[string]any{"id": id, "name": name, "size": len(zips[version]), "browser_download_url": gh.URL + "/dl/" + version}
	}
	release := func(action, repo, tag string, assets ...map[string]any) map[string]any {
		if assets == nil {
			assets = []map[string]any{}
		}
		return map[string]any{"action": action, "repository": map[string]any{"full_name": repo},
			"release": map[string]any{"tag_name": tag, "body": "Notes for " + tag, "html_url": "https://github.com/kai/kit/releases/tag/" + tag, "assets": assets}}
	}
	one := release("published", "kai/kit", "v1.1.14", asset(20, "kit.zip", "1.1.14"))

	for _, tt := range []struct {
		name, project, event, secret string
		payload                      any
		code                         int
		want                         string
	}{
		{"unsigned", "bezgelor-field-kit", "release", "", one, http.StatusUnauthorized, "bad signature"},
		{"another secret", "bezgelor-field-kit", "release", "not-the-secret", one, http.StatusUnauthorized, "bad signature"},
		{"no such hook", "nope", "release", secret, one, http.StatusNotFound, "no webhook"},
		{"ping", "bezgelor-field-kit", "ping", secret, map[string]any{"zen": "x"}, http.StatusOK, "ping"},
		{"push", "bezgelor-field-kit", "push", secret, map[string]any{}, http.StatusAccepted, "only release events"},
		{"edited", "bezgelor-field-kit", "release", secret, release("edited", "kai/kit", "v1.1.14", asset(20, "kit.zip", "1.1.14")), http.StatusAccepted, "only published"},
		{"other repository", "bezgelor-field-kit", "release", secret, release("published", "eve/kit", "v1.1.14", asset(20, "kit.zip", "1.1.14")), http.StatusConflict, "not linked to eve/kit"},
		{"two zips", "bezgelor-field-kit", "release", secret, release("published", "kai/kit", "v1.1.14", asset(20, "a.zip", "1.1.14"), asset(21, "b.zip", "1.1.14")), http.StatusAccepted, "several zips"},
		{"imported", "bezgelor-field-kit", "release", secret, one, http.StatusCreated, "1.1.14"},
		{"again", "bezgelor-field-kit", "release", secret, one, http.StatusUnprocessableEntity, "already exists"},
		{"tag and zip disagree", "bezgelor-field-kit", "release", secret, release("published", "kai/kit", "v2.0.0", asset(60, "kit.zip", "2.0.0")), http.StatusUnprocessableEntity, "toc.xml says 2.0.1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, h := deliver(tt.project, tt.event, tt.secret, tt.payload)
			if got := h.Imported + h.Skipped + h.Error; code != tt.code || !strings.Contains(got, tt.want) {
				t.Fatalf("%d %+v; want %d with %q", code, h, tt.code, tt.want)
			}
		})
	}

	v, _ := catalog.ParseVersion("1.1.14")
	rel, err := a.store.Release(ctx, "bezgelor-field-kit", v)
	if err != nil || rel.UploadedBy != 1 || rel.Changelog != "Notes for v1.1.14" || !strings.HasPrefix(rel.UploadAddr, "github-webhook") {
		t.Fatalf("webhook release: %+v, %v", rel, err)
	}
	_, body = staff.get("/staff/audit")
	for _, want := range []string{"hook.refused", "release.import.refused", "(webhook)", "project.hook"} {
		if !strings.Contains(body, want) {
			t.Fatalf("audit lacks %q", want)
		}
	}

	// An account that can no longer publish stops the imports.
	if err := a.store.RevokeRole(ctx, 1, catalog.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if code, h := deliver("bezgelor-field-kit", "release", secret, release("published", "kai/kit", "v1.1.14", asset(20, "kit.zip", "1.1.14"))); code != http.StatusForbidden {
		t.Fatalf("after the role went: %d %+v", code, h)
	}
	if err := a.store.GrantRole(ctx, 1, catalog.RoleAdmin, 0); err != nil {
		t.Fatal(err)
	}

	// A new secret retires the old one; turning it off removes the endpoint.
	staff.post("/p/bezgelor-field-kit/hook", url.Values{"action": {"create"}})
	if code, _ := deliver("bezgelor-field-kit", "ping", secret, map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("old secret after a new one: %d", code)
	}
	staff.post("/p/bezgelor-field-kit/hook", url.Values{"action": {"delete"}})
	if code, _ := deliver("bezgelor-field-kit", "ping", secret, map[string]any{}); code != http.StatusNotFound {
		t.Fatalf("after turning off: %d", code)
	}
}

func TestDiscoveryListing(t *testing.T) {
	a := newApp(t, nil)
	staff := a.browser()
	staff.signInStaff()
	form := url.Values{"name": {"Sharper Shadows"}, "kind": {"native"}, "license": {"MIT"}, "state": {"listed"}, "summary": {"Better shadows."}}
	if resp, body := staff.post("/projects", form); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Author&#39;s page") {
		t.Fatalf("native without the author's page: %d", resp.StatusCode)
	}
	form.Set("external_url", "https://example.org/shadows")
	if resp, body := staff.post("/projects", form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	p, err := a.store.Project(context.Background(), "sharper-shadows")
	if err != nil || !p.Discovery || p.ExternalURL != "https://example.org/shadows" {
		t.Fatalf("stored: %+v, %v", p, err)
	}

	anon := a.browser()
	_, body := anon.get("/p/sharper-shadows")
	if !strings.Contains(body, `id="discovery"`) || !strings.Contains(body, `href="https://example.org/shadows" rel="nofollow noopener noreferrer">Author's page</a>`) || strings.Contains(body, "/download") {
		t.Fatalf("project page: %s", body)
	}
	for _, path := range []string{"/p/sharper-shadows/upload", "/p/sharper-shadows/import"} {
		if resp, body := staff.get(path); resp.StatusCode != http.StatusConflict || !strings.Contains(body, "Built by DRED") {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
	}
	for _, tt := range []struct {
		path, want string
	}{
		{"/projects?q=shadows", "0 found"},
		{"/projects?q=shadows&discovery=1", "1 found"},
		{"/projects?kind=native", "1 found"},
	} {
		if _, body := anon.get(tt.path); !strings.Contains(body, tt.want) {
			t.Fatalf("%s: want %q", tt.path, tt.want)
		}
	}
	if _, body := anon.get("/projects?discovery=1"); !strings.Contains(body, "not built or checked by DRED") {
		t.Fatal("browse row lacks the badge")
	}
	if _, body := anon.get("/"); strings.Contains(body, "Sharper Shadows") {
		t.Fatal("the home page shows a discovery listing")
	}
	var list struct {
		Total    int `json:"total"`
		Projects []struct {
			Discovery   bool   `json:"discovery"`
			ExternalURL string `json:"external_url"`
		} `json:"projects"`
	}
	apiGet(t, anon, "/api/v1/projects?q=shadows", http.StatusOK, &list)
	if list.Total != 0 {
		t.Fatalf("API lists a discovery listing by default: %d", list.Total)
	}
	apiGet(t, anon, "/api/v1/projects?q=shadows&discovery=1", http.StatusOK, &list)
	if list.Total != 1 || !list.Projects[0].Discovery || list.Projects[0].ExternalURL != "https://example.org/shadows" {
		t.Fatalf("API with discovery=1: %+v", list)
	}
}

// Over https every cookie is __Host- prefixed (Secure, Path=/, no Domain), so
// a subdomain such as the forge cannot toss in a session or CSRF token; a bare
// name planted by one is ignored. Plain http (a local trial) keeps bare names.
func TestHostPrefixedCookies(t *testing.T) {
	const base = "https://dred.example.org"
	a := newApp(t, func(c *config.Config) { c.BaseURL = base })
	h := a.srvr.Handler()
	do := func(method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req := httptest.NewRequest(method, base+path, body)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", base)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	set := func(w *httptest.ResponseRecorder, name string) *http.Cookie {
		t.Helper()
		for _, c := range w.Result().Cookies() {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("no Set-Cookie %s in %v", name, w.Result().Header["Set-Cookie"])
		return nil
	}
	check := func(c *http.Cookie, site http.SameSite) {
		t.Helper()
		if !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite != site {
			t.Fatalf("%s: Secure %v HttpOnly %v Path %q Domain %q SameSite %v", c.Name, c.Secure, c.HttpOnly, c.Path, c.Domain, c.SameSite)
		}
	}

	csrf := set(do("GET", "/signin", nil), "__Host-dred_csrf")
	check(csrf, http.SameSiteStrictMode)
	check(set(do("GET", "/auth/stub/login", nil), "__Host-dred_login"), http.SameSiteLaxMode)

	hash, _ := auth.HashPassword("a long enough password")
	if err := a.store.SetLocalPassword(context.Background(), "kai", hash); err != nil {
		t.Fatal(err)
	}
	signin := url.Values{"name": {"kai"}, "password": {"a long enough password"}, "csrf": {csrf.Value}}
	w := do("POST", "/signin/local", signin, csrf)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sign-in: %d", w.Code)
	}
	session := set(w, "__Host-dred_session")
	check(session, http.SameSiteLaxMode)

	if w := do("GET", "/account", nil, session); w.Code != http.StatusOK {
		t.Fatalf("account with the prefixed session: %d", w.Code)
	}
	tossed := &http.Cookie{Name: "dred_session", Value: session.Value}
	if w := do("GET", "/account", nil, tossed); w.Code != http.StatusSeeOther {
		t.Fatalf("a bare-named session cookie was honoured: %d", w.Code)
	}
	planted := &http.Cookie{Name: "dred_csrf", Value: strings.Repeat("p", 43)}
	signin.Set("csrf", planted.Value)
	if w := do("POST", "/signin/local", signin, planted); w.Code != http.StatusForbidden {
		t.Fatalf("a bare-named CSRF cookie was honoured: %d", w.Code)
	}

	// Plain http keeps the bare names, without Secure.
	plain := newApp(t, nil)
	w = httptest.NewRecorder()
	plain.srvr.Handler().ServeHTTP(w, httptest.NewRequest("GET", plain.srv.URL+"/signin", nil))
	if c := set(w, "dred_csrf"); c.Secure {
		t.Fatal("Secure over plain http: the browser would drop it")
	}
}

// --- Open uploads and the moderation queue (spec 3.3, 3.4) ---------------------

func TestOpenUploadsAndQueue(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	player, other, staff, anon := a.browser(), a.browser(), a.browser(), a.browser()
	staff.signInStaff()

	// An account signs in, and needs 2-step verification before it may publish.
	player.signIn("stub", a.stub, "player-7")
	if resp, _ := player.post("/p/bezgelor-field-kit/v/1.7.0/withdraw", url.Values{"reason": {"test"}}); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "/account/2fa") {
		t.Fatalf("withdraw without 2-step: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := player.get("/projects/new"); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "/account/2fa") {
		t.Fatalf("new project without 2-step: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, page := player.get("/account/2fa?need=1&return=%2Fprojects%2Fnew"); !strings.Contains(page, "your authenticator app") ||
		!strings.Contains(page, "DRED desktop app") || !strings.Contains(page, "without spaces") ||
		!strings.Contains(page, "single sign-on") || !strings.Contains(page, "upload a release") ||
		strings.Contains(page, "Staff pages") || strings.Contains(page, "open it in the app") {
		t.Fatal("publishing setup must distinguish the authenticator from the desktop app")
	}
	player.enrol("player-7")
	if resp, _ := player.get("/projects/new"); resp.StatusCode != http.StatusOK {
		t.Fatalf("new project with 2-step: %d", resp.StatusCode)
	}
	if _, body := player.get("/"); !strings.Contains(body, `href="/projects/new"`) || strings.Contains(body, "Uploads are staff only") {
		t.Errorf("open uploads: nav and footer should say so")
	}
	createFieldKit(t, player, "listed")
	if resp, _ := player.get("/staff/queue"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("player in the queue: %d", resp.StatusCode)
	}

	// The upload terms come first.
	if resp, body := player.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", "release"), nil); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Accept the upload terms") {
		t.Fatalf("upload before the terms: %d %s", resp.StatusCode, body)
	}
	if _, body := player.get("/p/bezgelor-field-kit/upload"); !strings.Contains(body, `name="terms"`) {
		t.Errorf("upload form lacks the terms box")
	}
	resp, body := player.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", "release"), map[string]string{"terms": "on", "changelog": "**First**."})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/p/bezgelor-field-kit/v/1.1.14" {
		t.Fatalf("upload with the terms: %d %s", resp.StatusCode, body)
	}
	v114, _ := catalog.ParseVersion("1.1.14")
	rel, err := a.store.Release(ctx, "bezgelor-field-kit", v114)
	if err != nil || rel.State != catalog.ReleaseHeld || !strings.Contains(rel.HoldReason, "first release") || !strings.Contains(rel.HoldReason, "new author") || !rel.PublishedAt.IsZero() {
		t.Fatalf("first release: %+v %v", rel, err)
	}
	if _, body := player.get("/p/bezgelor-field-kit/upload"); strings.Contains(body, `name="terms"`) {
		t.Errorf("the terms box shows again after they were accepted")
	}

	// Held: the owner sees it, nobody else does, and it cannot be downloaded.
	if _, body := player.get("/p/bezgelor-field-kit/v/1.1.14"); !strings.Contains(body, `id="held"`) || !strings.Contains(body, "first release") {
		t.Errorf("owner's view of a held release:\n%s", body)
	}
	if _, body := staff.get("/p/bezgelor-field-kit/v/1.1.14"); !strings.Contains(body, "Submitted<b>"+rel.CreatedAt.UTC().Format("2006-01-02 15:04 UTC")) || !strings.Contains(body, "<strong>First</strong>") {
		t.Error("a held release should show the submission time and formatted changelog")
	}
	if _, body := player.get("/p/bezgelor-field-kit"); strings.Contains(body, "0001-01-01") {
		t.Error("the versions table shows an unset publication date")
	}
	for _, path := range []string{"/p/bezgelor-field-kit", "/api/v1/projects/bezgelor-field-kit", "/p/bezgelor-field-kit/v/1.1.14", "/p/bezgelor-field-kit/v/1.1.14/download", "/api/v1/projects/bezgelor-field-kit/releases/1.1.14"} {
		if resp, _ := anon.get(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("anonymous %s: %d", path, resp.StatusCode)
		}
	}
	if _, body := anon.get("/p/bezgelor-field-kit"); strings.Contains(body, "1.1.14") {
		t.Errorf("a held release shows on the public project page")
	}

	// Someone else's project is not theirs to upload to.
	other.signIn("other", a.other, "o-2")
	other.enrol("o-2")
	// (Its first release is still held, so the project is a draft nobody else can see.)
	if resp, _ := other.upload("bezgelor-field-kit", fieldKitZip(t, "1.9.0", "release"), map[string]string{"terms": "on"}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("upload to another's project: %d", resp.StatusCode)
	}
	if resp, _ := other.get("/p/bezgelor-field-kit/import"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("import page of another's project: %d", resp.StatusCode)
	}
	// The import page asks for the terms with a form of its own.
	if resp, _ := other.post("/projects", url.Values{"id": {"second"}, "name": {"Second"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("second project: %d", resp.StatusCode)
	}
	if _, body := other.get("/p/second/import"); !strings.Contains(body, `id="terms-form"`) {
		t.Errorf("import page lacks the terms form")
	}
	if resp, _ := other.post("/account/terms", url.Values{"terms": {"on"}, "return": {"/p/second/import"}}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/p/second/import" {
		t.Errorf("accepting the terms: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, body := other.get("/p/second/import"); strings.Contains(body, `id="terms-form"`) {
		t.Errorf("terms form shows after accepting")
	}

	// The moderator's queue.
	_, body = staff.get("/staff/queue")
	for _, want := range []string{"Bezgelor Field Kit", "1.1.14", "Player Seven", "the project&#39;s first release", "1 waiting"} {
		if !strings.Contains(body, want) {
			t.Fatalf("queue lacks %q:\n%s", want, body)
		}
	}
	decide := func(id int64, action, reason string) (*http.Response, string) {
		return staff.post("/staff/queue/"+strconv.FormatInt(id, 10), url.Values{"action": {action}, "reason": {reason}})
	}
	if resp, _ := decide(rel.ID, "reject", ""); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("reject without a reason: %d", resp.StatusCode)
	}
	if resp, _ := player.post("/staff/queue/"+strconv.FormatInt(rel.ID, 10), url.Values{"action": {"approve"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("player approving their own release: %d", resp.StatusCode)
	}
	if resp, _ := decide(rel.ID, "approve", ""); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve: %d", resp.StatusCode)
	}
	if resp, _ := decide(rel.ID, "approve", ""); resp.StatusCode != http.StatusConflict {
		t.Errorf("approving twice: %d", resp.StatusCode)
	}
	rel, _ = a.store.Release(ctx, "bezgelor-field-kit", v114)
	if rel.State != catalog.ReleasePublished || rel.PublishedAt.IsZero() {
		t.Fatalf("approved: %+v", rel)
	}
	if _, body := anon.get("/p/bezgelor-field-kit/v/1.1.14"); !strings.Contains(body, "Published<b>"+rel.PublishedAt.UTC().Format("2006-01-02 15:04 UTC")) || !strings.Contains(body, "<strong>First</strong>") {
		t.Error("an approved release should show the publication time and formatted changelog")
	}
	if resp, _ := anon.get("/p/bezgelor-field-kit/v/1.1.14/download"); resp.StatusCode != http.StatusOK {
		t.Errorf("download after approval: %d", resp.StatusCode)
	}

	for _, path := range []string{"/p/bezgelor-field-kit", "/api/v1/projects/bezgelor-field-kit", "/projects", "/api/v1/projects"} {
		if resp, body := anon.get(path); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Bezgelor Field Kit") {
			t.Errorf("approved project missing from %s: %d", path, resp.StatusCode)
		}
	}

	// A second release is held only as a new author's.
	if resp, _ := player.upload("bezgelor-field-kit", fieldKitZip(t, "1.2.0", "beta"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("second upload: %d", resp.StatusCode)
	}
	v120, _ := catalog.ParseVersion("1.2.0")
	rel2, _ := a.store.Release(ctx, "bezgelor-field-kit", v120)
	if rel2.State != catalog.ReleaseHeld || strings.Contains(rel2.HoldReason, "first release") || !strings.Contains(rel2.HoldReason, "new author") {
		t.Fatalf("second release: %+v", rel2)
	}
	if resp, _ := decide(rel2.ID, "reject", "ships a binary"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("reject: %d", resp.StatusCode)
	}
	rel2, _ = a.store.Release(ctx, "bezgelor-field-kit", v120)
	if rel2.State != catalog.ReleaseWithdrawn || rel2.WithdrawnReason != "ships a binary" {
		t.Fatalf("rejected: %+v", rel2)
	}
	if resp, _ := anon.get("/p/bezgelor-field-kit/v/1.2.0"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a rejected release is public: %d", resp.StatusCode)
	}
	if _, body := player.get("/p/bezgelor-field-kit/v/1.2.0"); !strings.Contains(body, "Rejected: ships a binary") {
		t.Errorf("author does not see the rejection")
	}
	if _, body := anon.get("/p/bezgelor-field-kit"); strings.Contains(body, "1.2.0") {
		t.Errorf("a rejected release shows on the public project page")
	}

	// Establish the author with three published releases.
	for _, v := range []string{"1.5.0", "1.6.0"} {
		ver, _ := catalog.ParseVersion(v)
		if _, err := a.store.CreateRelease(ctx, catalog.Release{ProjectID: "bezgelor-field-kit", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: "00", FileSize: 1,
			FileName: "x.zip", State: catalog.ReleasePublished, UploadedBy: rel.UploadedBy, UploadAddr: "127.0.0.1", CreatedAt: a.now(), PublishedAt: a.now()}); err != nil {
			t.Fatal(err)
		}
	}
	// A second upload cannot skip first review, even from an established author.
	fresh := catalog.Project{ID: "next", Name: "Next", Kind: catalog.KindAddon, State: catalog.StateDraft}
	if err := a.store.CreateProject(ctx, fresh, []int64{rel.UploadedBy}); err != nil {
		t.Fatal(err)
	}
	first, err := a.store.CreateRelease(ctx, catalog.Release{ProjectID: fresh.ID, Version: v114, Channel: catalog.ChannelRelease,
		State: catalog.ReleaseChecking, UploadedBy: rel.UploadedBy, CreatedAt: a.now()})
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []catalog.ReleaseState{catalog.ReleaseChecking, catalog.ReleaseHeld, catalog.ReleaseWithdrawn} {
		if state == catalog.ReleaseHeld {
			err = a.store.FinishCheck(ctx, first.ID, state, "first release", 0, a.now(), "", nil)
		} else if state == catalog.ReleaseWithdrawn {
			err = a.store.SetReleaseState(ctx, first.ID, catalog.ReleaseHeld, state, "rejected", a.now())
		}
		if err != nil {
			t.Fatal(err)
		}
		if why, err := a.srvr.holdReasons(ctx, fresh, rel.UploadedBy, "127.0.0.1", false, nil); err != nil || len(why) != 1 || !strings.Contains(why[0], "first release") {
			t.Errorf("prior upload %s, expected first review: %v %v", state, why, err)
		}
	}

	p, _ := a.store.Project(ctx, "bezgelor-field-kit")
	if why, err := a.srvr.holdReasons(ctx, p, rel.UploadedBy, "127.0.0.1", false, nil); err != nil || len(why) != 0 {
		t.Errorf("established author, known address: %v %v", why, err)
	}
	if why, _ := a.srvr.holdReasons(ctx, p, rel.UploadedBy, "203.0.113.5", false, nil); len(why) != 1 || !strings.Contains(why[0], "new address") {
		t.Errorf("established author, new address: %v", why)
	}
	if why, _ := a.srvr.holdReasons(ctx, p, rel.UploadedBy, "203.0.113.5", true, nil); len(why) != 0 {
		t.Errorf("staff are never held: %v", why)
	}
	if resp, _ := player.upload("bezgelor-field-kit", fieldKitZip(t, "1.7.0", "release"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("established upload: %d", resp.StatusCode)
	}
	v170, _ := catalog.ParseVersion("1.7.0")
	if r, _ := a.store.Release(ctx, "bezgelor-field-kit", v170); r.State != catalog.ReleasePublished {
		t.Errorf("established author's release: %+v", r)
	}

	// A release whose Lua calls something a moderator should see is held, however established its author.
	flagged := addonZip(t, zipEntry{"BezgelorFieldKit/toc.xml", `<Addon Name="BezgelorFieldKit" Version="1.8.0" APIVersion="16"/>`},
		zipEntry{"BezgelorFieldKit/FieldKit.lua", "local x = MarketplaceLib.GetItem()"})
	if resp, body := player.upload("bezgelor-field-kit", flagged, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("flagged upload: %d %s", resp.StatusCode, body)
	}
	v180, _ := catalog.ParseVersion("1.8.0")
	if r, _ := a.store.Release(ctx, "bezgelor-field-kit", v180); r.State != catalog.ReleaseHeld || r.HoldReason != "review flags: marketplace" {
		t.Errorf("flagged release: %+v", r)
	}
	// A file that is not on the allowlist is refused outright, for staff too.
	exe := addonZip(t, zipEntry{"BezgelorFieldKit/toc.xml", `<Addon Name="BezgelorFieldKit" Version="1.9.0" APIVersion="16"/>`}, zipEntry{"BezgelorFieldKit/helper.exe", "x"})
	if resp, body := player.upload("bezgelor-field-kit", exe, nil); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "not an allowed file type") {
		t.Errorf("an executable: %d", resp.StatusCode)
	}

	// Owners and staff can withdraw a published version. Never expose the
	// controls to other publishers, or let owners bypass the review queue.
	const projectPage = "/p/bezgelor-field-kit"
	const versionPage = projectPage + "/v/1.7.0"
	const withdraw = versionPage + "/withdraw"
	for _, b := range []*browser{player, staff, other, anon} {
		allowed := b == player || b == staff
		_, page := b.get(projectPage)
		if strings.Contains(page, versionPage+"#withdraw") != allowed || strings.Contains(page, "/v/1.8.0#withdraw") {
			t.Errorf("wrong withdrawal links for viewer (allowed %t)", allowed)
		}
		if allowed {
			_, link, _ := strings.Cut(page, versionPage+"#withdraw")
			link, _, _ = strings.Cut(link, "</a>")
			if !strings.Contains(link, `aria-label="Withdraw 1.7.0"`) || !strings.Contains(link, `title="Withdraw 1.7.0"`) ||
				!strings.Contains(link, "<svg") || strings.Contains(link, "Withdraw…") {
				t.Error("expected an icon with an accessible name and tooltip for the published version")
			}
		}
		_, page = b.get(versionPage)
		if strings.Contains(page, `id="withdraw"`) != allowed {
			t.Errorf("wrong withdrawal form visibility (allowed %t)", allowed)
		}
	}
	if resp, _ := other.post(withdraw, url.Values{"reason": {"crashes on load"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("another publisher withdrawing: %d", resp.StatusCode)
	}
	if resp, _ := player.post(withdraw, url.Values{"reason": {"oops"}, "csrf": {"bad"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("withdraw with bad CSRF: %d", resp.StatusCode)
	}
	if resp, _ := player.post(projectPage+"/v/1.8.0/withdraw", url.Values{"reason": {"held"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("withdraw held release: %d", resp.StatusCode)
	}
	for _, invalid := range []string{"  ", strings.Repeat("x", 501)} {
		if resp, _ := player.post(withdraw, url.Values{"reason": {invalid}}); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("withdraw with invalid reason: %d", resp.StatusCode)
		}
	}
	if resp, _ := player.post(withdraw, url.Values{"reason": {"crashes on load"}}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != versionPage {
		t.Fatalf("owner withdrawal: %d", resp.StatusCode)
	}
	if resp, _ := staff.post(withdraw, url.Values{"reason": {"overwrite"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("repeat withdrawal: %d", resp.StatusCode)
	}
	if _, body := anon.get(versionPage); !strings.Contains(body, "Withdrawn: crashes on load") {
		t.Errorf("withdrawn release page:\n%s", body)
	}
	if _, body := player.get(versionPage); strings.Contains(body, `id="withdraw"`) {
		t.Error("withdrawn release still offers withdrawal")
	}
	if resp, _ := anon.get(versionPage + "/download"); resp.StatusCode != http.StatusGone {
		t.Errorf("download of a withdrawn release: %d", resp.StatusCode)
	}
	var api apiProject
	if resp, body := anon.get("/api/v1/projects/bezgelor-field-kit"); resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &api) != nil || api.Latest["release"] != "1.6.0" {
		t.Errorf("expected fallback to the last published version, got %v", api.Latest)
	}
	log, _ := a.store.AuditLog(ctx, 100, 0)
	seen := map[string]bool{}
	for _, e := range log {
		seen[e.Action] = true
		if e.Action == "release.withdraw" && (e.ActorID != player.viewer().User.ID || e.Detail != "crashes on load") {
			t.Errorf("wrong withdrawal audit record: %+v", e)
		}
	}
	for _, want := range []string{"terms.accept", "release.hold", "release.approve", "release.reject", "release.publish", "release.withdraw"} {
		if !seen[want] {
			t.Errorf("audit log lacks %s", want)
		}
	}
}

func TestUploadsClosedByDefault(t *testing.T) {
	a := newApp(t, nil)
	player := a.browser()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	if resp, body := player.get("/projects/new"); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Uploads are closed") {
		t.Errorf("closed: %d", resp.StatusCode)
	}
	if _, body := player.get("/"); strings.Contains(body, `href="/projects/new"`) || !strings.Contains(body, "Uploads are staff only") {
		t.Errorf("closed uploads: nav and footer should say so")
	}
}

// --- Upload tokens and the upload API (spec 3.3) --------------------------------

func TestUploadTokensAndAPI(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	player, other := a.browser(), a.browser()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	createFieldKit(t, player, "listed")
	if resp, _ := player.post("/projects", url.Values{"id": {"second"}, "name": {"Second"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("second project: %d", resp.StatusCode)
	}
	other.signIn("other", a.other, "o-2")
	other.enrol("o-2")
	if resp, _ := other.get("/p/bezgelor-field-kit/tokens"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("tokens page of another's project: %d", resp.StatusCode)
	}
	if resp, _ := other.post("/p/bezgelor-field-kit/tokens", url.Values{"action": {"create"}, "name": {"x"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("making a token on another's project: %d", resp.StatusCode)
	}

	makeToken := func(project, name string) string {
		t.Helper()
		resp, body := player.post("/p/"+project+"/tokens", url.Values{"action": {"create"}, "name": {name}})
		m := regexp.MustCompile(`id="token-value"[^>]*>(dred_[A-Za-z0-9_-]{43})<`).FindStringSubmatch(body)
		if resp.StatusCode != http.StatusCreated || m == nil {
			t.Fatalf("make token: %d\n%s", resp.StatusCode, body)
		}
		return m[1]
	}
	if resp, _ := player.post("/p/bezgelor-field-kit/tokens", url.Values{"action": {"create"}, "name": {""}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("token without a name: %d", resp.StatusCode)
	}
	tok := makeToken("bezgelor-field-kit", "CI")
	tok2 := makeToken("second", "elsewhere")
	if _, body := player.get("/p/bezgelor-field-kit/tokens"); strings.Contains(body, tok) || !strings.Contains(body, "CI") || !strings.Contains(body, "never") {
		t.Errorf("tokens page shows the token again, or lacks the row:\n%s", body)
	}

	call := func(token, project, contentType string, body []byte, query string) (*http.Response, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/api/v1/projects/"+project+"/releases"+query, bytes.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}
	multipartZip := func(data []byte, fields map[string]string) ([]byte, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			mw.WriteField(k, v)
		}
		fw, _ := mw.CreateFormFile("file", "addon.zip")
		fw.Write(data)
		mw.Close()
		return buf.Bytes(), mw.FormDataContentType()
	}
	body, ct := multipartZip(fieldKitZip(t, "1.1.14", "release"), map[string]string{"changelog": "From CI."})

	if resp, _ := call("", "bezgelor-field-kit", ct, body, ""); resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
		t.Errorf("no token: %d", resp.StatusCode)
	}
	if resp, _ := call("dred_nonsense", "bezgelor-field-kit", ct, body, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad token: %d", resp.StatusCode)
	}
	if resp, out := call(tok2, "bezgelor-field-kit", ct, body, ""); resp.StatusCode != http.StatusForbidden || !strings.Contains(out["error"].(string), "another project") {
		t.Errorf("token of another project: %d %v", resp.StatusCode, out)
	}
	// The terms must have been accepted, on the web, before a token publishes for a non-staff author.
	if resp, out := call(tok, "bezgelor-field-kit", ct, body, ""); resp.StatusCode != http.StatusForbidden || !strings.Contains(out["error"].(string), "upload terms") {
		t.Errorf("before the terms: %d %v", resp.StatusCode, out)
	}
	if resp, _ := player.post("/account/terms", url.Values{"terms": {"on"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("terms: %d", resp.StatusCode)
	}
	resp, out := call(tok, "bezgelor-field-kit", ct, body, "")
	if resp.StatusCode != http.StatusCreated || out["version"] != "1.1.14" || out["state"] != "held" || !strings.Contains(out["hold_reason"].(string), "first release") ||
		out["url"] != a.cfg.BaseURL+"/p/bezgelor-field-kit/v/1.1.14" {
		t.Fatalf("multipart upload: %d %v", resp.StatusCode, out)
	}
	v114, _ := catalog.ParseVersion("1.1.14")
	rel, err := a.store.Release(ctx, "bezgelor-field-kit", v114)
	if err != nil || rel.Changelog != "From CI." || !strings.HasPrefix(rel.UploadAddr, "token CI ") {
		t.Fatalf("stored release: %+v %v", rel, err)
	}
	if resp, out := call(tok, "bezgelor-field-kit", ct, body, ""); resp.StatusCode != http.StatusConflict {
		t.Errorf("same version again: %d %v", resp.StatusCode, out)
	}
	// A raw zip body, with the rest in the query.
	resp, out = call(tok, "bezgelor-field-kit", "application/zip", fieldKitZip(t, "1.2.0", "beta"), "?channel=beta&version=1.2.0")
	if resp.StatusCode != http.StatusCreated || out["version"] != "1.2.0" {
		t.Fatalf("raw upload: %d %v", resp.StatusCode, out)
	}
	if resp, out := call(tok, "bezgelor-field-kit", "application/zip", fieldKitZip(t, "1.3.0", "release"), "?version=9.9.9"); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(out["error"].(string), "toc.xml says") {
		t.Errorf("wrong expected version: %d %v", resp.StatusCode, out)
	}
	if resp, out := call(tok, "bezgelor-field-kit", "application/zip", []byte("not a zip"), ""); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("not a zip: %d %v", resp.StatusCode, out)
	}
	if list, _ := a.store.ProjectTokens(ctx, "bezgelor-field-kit"); len(list) != 1 || list[0].LastUsedAt.IsZero() {
		t.Errorf("last use not stamped: %+v", list)
	}

	// Revoking stops it.
	list, _ := a.store.ProjectTokens(ctx, "bezgelor-field-kit")
	if resp, _ := other.post("/p/bezgelor-field-kit/tokens", url.Values{"action": {"revoke"}, "id": {strconv.FormatInt(list[0].ID, 10)}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("revoking another's token: %d", resp.StatusCode)
	}
	if resp, _ := player.post("/p/bezgelor-field-kit/tokens", url.Values{"action": {"revoke"}, "id": {strconv.FormatInt(list[0].ID, 10)}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	if resp, _ := call(tok, "bezgelor-field-kit", "application/zip", fieldKitZip(t, "1.4.0", "release"), ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("revoked token: %d", resp.StatusCode)
	}
	if _, page := player.get("/p/bezgelor-field-kit/tokens"); !strings.Contains(page, "revoked") {
		t.Errorf("revoked token not shown as revoked")
	}
	// A limit of working tokens per project.
	for i := 0; i < maxTokens; i++ {
		if resp, _ := player.post("/p/second/tokens", url.Values{"action": {"create"}, "name": {"t" + strconv.Itoa(i)}}); i < maxTokens-1 && resp.StatusCode != http.StatusCreated {
			t.Fatalf("token %d: %d", i, resp.StatusCode)
		}
	}
	if resp, _ := player.post("/p/second/tokens", url.Values{"action": {"create"}, "name": {"one too many"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("over the limit: %d", resp.StatusCode)
	}
	log, _ := a.store.AuditLog(ctx, 100, 0)
	for _, e := range log {
		if strings.Contains(e.Detail, "dred_") || strings.Contains(e.Target, "dred_") {
			t.Errorf("a token reached the audit log: %+v", e)
		}
	}
}

// --- Signed release records (spec 3.5) -------------------------------------------

type brokenSigner struct{ signing.Signer }

func (brokenSigner) Sign(context.Context, signing.Record) (signing.Signed, error) {
	return signing.Signed{}, errors.New("signing service: connection refused")
}

// verifyAPIRelease checks a release's signed record from the open API against the published key.
func verifyAPIRelease(t *testing.T, a *app, project, version string) {
	t.Helper()
	resp, err := http.Get(a.srv.URL + "/api/v1/key")
	if err != nil {
		t.Fatal(err)
	}
	var k map[string]string
	json.NewDecoder(resp.Body).Decode(&k)
	resp.Body.Close()
	pub, _ := base64.StdEncoding.DecodeString(k["public_key"])
	resp, err = http.Get(a.srv.URL + "/api/v1/projects/" + project + "/releases/" + version)
	if err != nil {
		t.Fatal(err)
	}
	var rel struct {
		Project, Version, Channel string
		PublishedAt               time.Time `json:"published_at"`
		File                      struct{ SHA256 string }
		Signed                    *struct {
			KeyID     string `json:"key_id"`
			Signature string
		}
	}
	json.NewDecoder(resp.Body).Decode(&rel)
	resp.Body.Close()
	if rel.Signed == nil || rel.Signed.KeyID != k["key_id"] {
		t.Fatalf("%s %s carries no signed record: %+v", project, version, rel)
	}
	sig, _ := base64.StdEncoding.DecodeString(rel.Signed.Signature)
	err = signing.Verify(pub, signing.Signed{Record: signing.Record{Project: rel.Project, Version: rel.Version, Channel: rel.Channel, SHA256: rel.File.SHA256, PublishedAt: rel.PublishedAt},
		KeyID: rel.Signed.KeyID, Signature: sig})
	if err != nil {
		t.Errorf("%s %s: the record from the API does not verify: %v", project, version, err)
	}
}

func TestSignedReleases(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	if resp, _ := a.browser().get("/api/v1/key"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("key on a DRED without a signer: %d", resp.StatusCode)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	svc, err := signing.NewService(priv, filepath.Join(t.TempDir(), "signed.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	a.srvr.SetSigner(svc)
	staff, player := a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	createFieldKit(t, player, "listed")

	// A staff upload is published and signed at once.
	other := a.browser()
	other.signIn("other", a.other, "o-2")
	other.enrol("o-2")
	if resp, _ := staff.post("/projects", url.Values{"id": {"staffs"}, "name": {"Staffs"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("project: %d", resp.StatusCode)
	}
	staffZip := addonZip(t, zipEntry{"Staffs/toc.xml", `<Addon Name="Staffs" Version="1.0.0" APIVersion="16"/>`}, zipEntry{"Staffs/S.lua", "-- s"})
	if resp, body := staff.upload("staffs", staffZip, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("staff upload: %d %s", resp.StatusCode, body)
	}
	verifyAPIRelease(t, a, "staffs", "1.0.0")
	if _, body := a.browser().get("/p/staffs/v/1.0.0"); !strings.Contains(body, `id="signed"`) {
		t.Errorf("release page lacks the signed record")
	}

	// A held release is signed when it is approved, at the approval time.
	if resp, body := player.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", "release"), map[string]string{"terms": "on"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("player upload: %d %s", resp.StatusCode, body)
	}
	v114, _ := catalog.ParseVersion("1.1.14")
	rel, _ := a.store.Release(ctx, "bezgelor-field-kit", v114)
	if rel.State != catalog.ReleaseHeld || rel.KeyID != "" || len(rel.Signature) != 0 {
		t.Fatalf("held release: %+v", rel)
	}
	// With the signing service down nothing is approved, and nothing is half-done.
	a.srvr.SetSigner(brokenSigner{svc})
	if resp, _ := staff.post("/staff/queue/"+strconv.FormatInt(rel.ID, 10), url.Values{"action": {"approve"}}); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("approve with the signer down: %d", resp.StatusCode)
	}
	if got, _ := a.store.Release(ctx, "bezgelor-field-kit", v114); got.State != catalog.ReleaseHeld {
		t.Errorf("state after a failed approval: %s", got.State)
	}
	if resp, body := staff.upload("staffs", addonZip(t, zipEntry{"Staffs/toc.xml", `<Addon Name="Staffs" Version="1.1.0" APIVersion="16"/>`}, zipEntry{"Staffs/S.lua", "-- s"}), nil); resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "signing service") {
		t.Errorf("staff upload with the signer down: %d", resp.StatusCode)
	}
	v110, _ := catalog.ParseVersion("1.1.0")
	if _, err := a.store.Release(ctx, "staffs", v110); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("a release was stored although it could not be signed: %v", err)
	}
	a.srvr.SetSigner(svc)
	if resp, _ := staff.post("/staff/queue/"+strconv.FormatInt(rel.ID, 10), url.Values{"action": {"approve"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve: %d", resp.StatusCode)
	}
	verifyAPIRelease(t, a, "bezgelor-field-kit", "1.1.14")
	// The service will not sign a different file for a version it has signed.
	if _, err := svc.Sign(ctx, signing.Record{Project: "staffs", Version: "1.0.0", Channel: "release", SHA256: strings.Repeat("0", 64), PublishedAt: a.now()}); !errors.Is(err, signing.ErrConflict) {
		t.Errorf("a second file for a signed version: %v", err)
	}
}

// --- Reports, claims and hiding (spec 3.7) --------------------------------------

func TestReportsClaimsAndHiding(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.ClaimsAgent = config.Agent{Name: "Kaihanga", Email: "agent@example.org"} })
	a.srvr.reportLimit = ratelimit.New(6000, 1000)
	staff, player, anon := a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	createFieldKit(t, staff, "listed")
	if resp, body := staff.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", "release"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", resp.StatusCode, body)
	}

	if _, body := anon.get("/p/bezgelor-field-kit"); !strings.Contains(body, "/p/bezgelor-field-kit/report") || !strings.Contains(body, "/p/bezgelor-field-kit/claim") {
		t.Errorf("project page lacks the report and claim links")
	}
	if _, body := anon.get("/p/bezgelor-field-kit/claim"); !strings.Contains(body, `id="claims-agent">Kaihanga, <a href="mailto:agent@example.org">`) {
		t.Errorf("the claim form does not name the agent")
	}
	if _, body := anon.get("/p/bezgelor-field-kit/report"); strings.Contains(body, "claims-agent") {
		t.Errorf("the report form names the claims agent")
	}
	if _, body := anon.get("/p/bezgelor-field-kit/v/1.1.14"); !strings.Contains(body, "/report?v=1.1.14") {
		t.Errorf("release page lacks its report link")
	}
	if resp, body := anon.get("/p/bezgelor-field-kit/report?v=1.1.14"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `value="1.1.14"`) {
		t.Errorf("report form: %d", resp.StatusCode)
	}
	post := func(b *browser, path string, vals url.Values) (*http.Response, string) {
		return b.post("/p/bezgelor-field-kit/"+path, vals)
	}
	if resp, body := post(anon, "report", url.Values{"kind": {"malware"}, "detail": {"short"}}); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Say what is wrong") {
		t.Errorf("a report with no detail: %d", resp.StatusCode)
	}
	if resp, _ := post(anon, "report", url.Values{"kind": {"nonsense"}, "detail": {"this is long enough"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("a report of a made-up kind: %d", resp.StatusCode)
	}
	if resp, _ := post(anon, "report", url.Values{"kind": {"copyright"}, "detail": {"this is long enough"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("a copyright claim through the plain report form: %d", resp.StatusCode)
	}
	if resp, body := post(anon, "report", url.Values{"kind": {"malware"}, "version": {"1.1.14"}, "detail": {"It opens a network connection."}}); resp.StatusCode != http.StatusCreated || !strings.Contains(body, `id="report-done"`) {
		t.Fatalf("an anonymous report: %d %s", resp.StatusCode, body)
	}
	if resp, _ := post(player, "report", url.Values{"kind": {"broken"}, "detail": {"Crashes on load for me."}}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a signed-in report: %d", resp.StatusCode)
	}

	claim := url.Values{"name": {"A. Writer"}, "contact": {"writer@example.org"}, "detail": {"The icon is my artwork, from example.org/art."}, "signature": {"A. Writer"}}
	if resp, body := post(anon, "claim", claim); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Tick both statements") {
		t.Errorf("a claim without the statements: %d", resp.StatusCode)
	}
	claim.Set("good_faith", "on")
	claim.Set("accurate", "on")
	bad := url.Values{}
	for k, v := range claim {
		bad[k] = v
	}
	bad.Set("contact", "not an email")
	if resp, _ := post(anon, "claim", bad); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("a claim with no email: %d", resp.StatusCode)
	}
	if resp, _ := post(anon, "claim", claim); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a claim: %d", resp.StatusCode)
	}
	reps, total, _ := a.store.OpenReports(ctx, 10, 0)
	if total != 3 || reps[0].Kind != catalog.ReportMalware || reps[0].Version != "1.1.14" || reps[0].ReporterID != 0 || reps[1].ReporterID == 0 ||
		reps[2].Kind != catalog.ReportCopyright || reps[2].Claimant != "A. Writer" || reps[2].Contact != "writer@example.org" || !strings.Contains(reps[2].Detail, "Signed: A. Writer") {
		t.Fatalf("stored reports: %+v", reps)
	}

	// Only moderators see them, and the claimant's address is for them alone.
	if resp, _ := anon.get("/staff/queue"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("anonymous queue: %d", resp.StatusCode)
	}
	if resp, _ := player.get("/staff/queue"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("player queue: %d", resp.StatusCode)
	}
	_, body := staff.get("/staff/queue")
	for _, want := range []string{"3 open reports", "It opens a network connection.", "Crashes on load", "writer@example.org", "claimant A. Writer"} {
		if !strings.Contains(body, want) {
			t.Fatalf("queue lacks %q:\n%s", want, body)
		}
	}
	if _, pub := anon.get("/p/bezgelor-field-kit"); strings.Contains(pub, "writer@example.org") || strings.Contains(pub, "network connection") {
		t.Errorf("a report leaked onto a public page")
	}
	if resp, _ := staff.post("/staff/reports/"+itoa(reps[0].ID), url.Values{"reason": {""}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("closing without a note: %d", resp.StatusCode)
	}
	if resp, _ := player.post("/staff/reports/"+itoa(reps[0].ID), url.Values{"reason": {"x"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a player closing a report: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/staff/reports/"+itoa(reps[0].ID), url.Values{"reason": {"Checked: it only talks to the game server."}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("closing: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/staff/reports/"+itoa(reps[0].ID), url.Values{"reason": {"again"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("closing twice: %d", resp.StatusCode)
	}
	if _, total, _ := a.store.OpenReports(ctx, 10, 0); total != 2 {
		t.Errorf("open after closing one: %d", total)
	}

	// A moderator hides the project, and lists it again.
	if resp, _ := player.post("/p/bezgelor-field-kit/state", url.Values{"state": {"hidden"}, "reason": {"x"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a player hiding a project: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/p/bezgelor-field-kit/state", url.Values{"state": {"hidden"}, "reason": {""}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("hiding without a reason: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/p/bezgelor-field-kit/state", url.Values{"state": {"draft"}, "reason": {"x"}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("an odd state: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/p/bezgelor-field-kit/state", url.Values{"state": {"hidden"}, "reason": {"claim under review"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("hide: %d", resp.StatusCode)
	}
	if resp, _ := anon.get("/p/bezgelor-field-kit"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a hidden project is public: %d", resp.StatusCode)
	}
	if resp, _ := anon.get("/p/bezgelor-field-kit/report"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a hidden project takes reports from the public: %d", resp.StatusCode)
	}
	if resp, _ := staff.get("/p/bezgelor-field-kit"); resp.StatusCode != http.StatusOK {
		t.Errorf("staff cannot see a hidden project: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/p/bezgelor-field-kit/state", url.Values{"state": {"listed"}, "reason": {"claim withdrawn"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("list again: %d", resp.StatusCode)
	}
	if resp, _ := anon.get("/p/bezgelor-field-kit"); resp.StatusCode != http.StatusOK {
		t.Errorf("a listed project is not public: %d", resp.StatusCode)
	}
	log, _ := a.store.AuditLog(ctx, 100, 0)
	seen := map[string]bool{}
	for _, e := range log {
		seen[e.Action] = true
	}
	for _, want := range []string{"report.malware", "report.broken", "report.copyright", "report.close", "project.state"} {
		if !seen[want] {
			t.Errorf("audit log lacks %s", want)
		}
	}

	// A flood from one address is slowed.
	a.srvr.reportLimit = ratelimit.New(1, 2)
	codes := map[int]int{}
	for i := 0; i < 4; i++ {
		resp, _ := post(anon, "report", url.Values{"kind": {"other"}, "detail": {"a long enough report " + strconv.Itoa(i)}})
		codes[resp.StatusCode]++
	}
	if codes[http.StatusCreated] != 2 || codes[http.StatusTooManyRequests] != 2 {
		t.Errorf("report flood: %v", codes)
	}
}

// --- The virus scan (spec 3.4) ----------------------------------------------------

func TestVirusScan(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) {
		// A stand-in for clamscan: infected when standard input holds EVIL.
		c.ScanCommand = []string{"sh", "-c", `if LC_ALL=C grep -aq EVIL; then echo "stdin: Test.Signature FOUND"; exit 1; fi; exit 0`}
	})
	staff := a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")
	zipWith := func(version, lua string) []byte {
		// The mock scanner reads raw ZIP bytes. Deflate can hide the signature.
		return addonZipMethod(t, zip.Store, zipEntry{"BezgelorFieldKit/toc.xml", `<Addon Name="BezgelorFieldKit" Version="` + version + `" APIVersion="16"/>`}, zipEntry{"BezgelorFieldKit/FieldKit.lua", lua})
	}
	rel := func(v string) catalog.Release {
		ver, _ := catalog.ParseVersion(v)
		r, err := a.store.Release(ctx, "bezgelor-field-kit", ver)
		if err != nil {
			t.Fatalf("release %s: %v", v, err)
		}
		return r
	}
	// An upload waits in the queue, out of sight, until the scan has run.
	clean := zipWith("1.0.0", "-- fine")
	if resp, body := staff.upload("bezgelor-field-kit", clean, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("clean upload: %d %s", resp.StatusCode, body)
	}
	if r := rel("1.0.0"); r.State != catalog.ReleaseChecking {
		t.Fatalf("a fresh upload: %+v", r)
	}
	if _, body := staff.get("/p/bezgelor-field-kit/v/1.0.0"); !strings.Contains(body, "Waiting for the virus scan") {
		t.Errorf("the owner's page does not say it is waiting: %s", body)
	}
	if resp, _ := a.browser().get("/p/bezgelor-field-kit/v/1.0.0"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a release in the queue is public: %d", resp.StatusCode)
	}
	a.srvr.scanPending(ctx)
	if r := rel("1.0.0"); r.State != catalog.ReleasePublished || r.PublishedAt.IsZero() {
		t.Fatalf("after the scan: %+v", r)
	}
	// A flagged file is removed, the version is spent, and the same file is not taken again.
	bad := zipWith("1.1.0", "-- EVIL")
	if resp, body := staff.upload("bezgelor-field-kit", bad, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("infected upload: %d %s", resp.StatusCode, body)
	}
	flagged := rel("1.1.0")
	a.srvr.scanPending(ctx)
	if r := rel("1.1.0"); r.State != catalog.ReleaseDeleted || !strings.Contains(r.WithdrawnReason, "Test.Signature FOUND") {
		t.Errorf("a flagged release: %+v", r)
	}
	if _, err := a.srvr.blobs.Open(flagged.FileSHA256, ".zip"); err == nil {
		t.Error("the flagged file is still stored")
	}
	if resp, body := staff.upload("bezgelor-field-kit", bad, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("the same version again: %d %s", resp.StatusCode, body)
	}
	// A scanner that cannot answer is not a clean bill: the release waits for a person, staff or not.
	a.srvr.scanner = scan.New([]string{"sh", "-c", "exit 2"}, time.Second, 1)
	if resp, body := staff.upload("bezgelor-field-kit", zipWith("1.2.0", "-- fine"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload with a broken scanner: %d %s", resp.StatusCode, body)
	}
	a.srvr.scanPending(ctx)
	held := rel("1.2.0")
	if held.State != catalog.ReleaseHeld || held.Checks != catalog.CheckedAddon|catalog.ScanUnavailable || !strings.Contains(held.HoldReason, "virus scanner could not check") {
		t.Fatalf("release with a broken scanner: %+v", held)
	}
	// Approving it scans again: with the scanner still down it cannot be approved.
	approve := func(id int64) (*http.Response, string) {
		return staff.post("/staff/queue/"+strconv.FormatInt(id, 10), url.Values{"action": {"approve"}})
	}
	if resp, _ := approve(held.ID); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("approving with the scanner down: %d", resp.StatusCode)
	}
	if r := rel("1.2.0"); r.State != catalog.ReleaseHeld {
		t.Errorf("a release approved without a scan: %+v", r)
	}
	// A file the signatures learned about since the upload is caught on approval.
	a.srvr.scanner = scan.New([]string{"sh", "-c", `if LC_ALL=C grep -aq EVIL; then echo "stdin: Late.Signature FOUND"; exit 1; fi; exit 0`}, time.Second, 1)
	sum, size, err := a.srvr.blobs.Put(strings.NewReader("EVIL late"), ".zip")
	if err != nil {
		t.Fatal(err)
	}
	ver, _ := catalog.ParseVersion("1.3.0")
	late, err := a.store.CreateRelease(ctx, catalog.Release{ProjectID: "bezgelor-field-kit", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: sum, FileSize: size, FileName: "x.zip",
		State: catalog.ReleaseHeld, HoldReason: "a new author", UploadedBy: held.UploadedBy, UploadAddr: "203.0.113.9", CreatedAt: a.now()})
	if err != nil {
		t.Fatal(err)
	}
	if resp, body := approve(late.ID); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Late.Signature FOUND") {
		t.Errorf("approving a flagged file: %d %s", resp.StatusCode, body)
	}
	if r := rel("1.3.0"); r.State != catalog.ReleaseDeleted {
		t.Errorf("a flagged release after approval: %+v", r)
	}
	// Approving a clean one goes through, and the scan is not asked twice by the queue.
	if resp, body := approve(held.ID); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("approving a clean release: %d %s", resp.StatusCode, body)
	}
	if r := rel("1.2.0"); r.State != catalog.ReleasePublished {
		t.Errorf("after approval: %+v", r)
	}
}

// --- Editing a project, and the rules for creating one ----------------------------

func TestEditProject(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	player, other, staff, anon := a.browser(), a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	other.signIn("other", a.other, "o-2")
	other.enrol("o-2")

	mk := func(b *browser, id, state string) (*http.Response, string) {
		return b.post("/projects", url.Values{"id": {id}, "name": {"Name " + id}, "kind": {"addon"}, "license": {"MIT"}, "state": {state}})
	}
	if resp, body := mk(player, "hid", "hidden"); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "A moderator hides a project") {
		t.Errorf("a player creating a hidden project: %d", resp.StatusCode)
	}
	if resp, _ := mk(player, "mine", "listed"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	if resp, _ := mk(other, "theirs", "listed"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	for i := 1; i < maxUnpublished; i++ {
		if resp, _ := mk(player, "p"+strconv.Itoa(i), "draft"); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("project %d: %d", i, resp.StatusCode)
		}
	}
	if resp, body := mk(player, "toomany", "listed"); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "10 unpublished projects") {
		t.Errorf("past the cap: %d", resp.StatusCode)
	}
	if resp, _ := mk(staff, "staffs-1", "listed"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("staff are not capped: %d", resp.StatusCode)
	}

	if resp, _ := anon.get("/p/mine/edit"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("anonymous edit: %d", resp.StatusCode)
	}
	if resp, _ := other.get("/p/mine/edit"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("another's draft project: %d", resp.StatusCode)
	}
	if resp, _ := other.post("/p/mine/edit", url.Values{"name": {"Taken Over"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("editing another's project: %d", resp.StatusCode)
	}
	if resp, body := player.get("/p/mine/edit"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `value="Name mine"`) || !strings.Contains(body, `id="id" value="mine" disabled`) {
		t.Fatalf("edit form: %d\n%s", resp.StatusCode, body)
	}
	// The owner can edit a private draft, then archive it after approval.
	if resp, _ := player.post("/p/mine/edit", url.Values{"name": {"Mine"}, "license": {"MIT"}, "state": {"draft"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("edit private draft: %d", resp.StatusCode)
	}
	ver, _ := catalog.ParseVersion("1.0.0")
	first, err := a.store.CreateRelease(ctx, catalog.Release{ProjectID: "mine", Version: ver, Channel: catalog.ChannelRelease,
		State: catalog.ReleaseHeld, UploadedBy: player.viewer().User.ID, CreatedAt: a.now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.ApproveRelease(ctx, first.ID, a.now(), "", nil); err != nil {
		t.Fatal(err)
	}
	if _, body := player.get("/p/mine/edit"); !strings.Contains(body, `<select id="state"`) {
		t.Fatal("owner cannot change visibility after approval")
	}
	edit := url.Values{"name": {"Mine Renamed"}, "author": {"The Team"}, "summary": {"Now with a summary."}, "description": {"Para one.\n\nPara two."}, "license": {"AGPL-3.0-only"},
		"categories": {"ui, tools"}, "source_url": {"https://example.org/src"}, "state": {"archived"}}
	if resp, body := player.post("/p/mine/edit", edit); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("edit: %d %s", resp.StatusCode, body)
	}
	p, _ := a.store.Project(ctx, "mine")
	if p.Name != "Mine Renamed" || p.Author != "The Team" || p.License != "AGPL-3.0-only" || strings.Join(p.Categories, ",") != "tools,ui" || p.State != catalog.StateArchived || p.SourceURL != "https://example.org/src" {
		t.Fatalf("stored: %+v", p)
	}
	for field, bad := range map[string]string{"name": "", "license": "not a licence!", "source_url": "javascript:alert(1)", "state": "hidden"} {
		v := url.Values{}
		for k, x := range edit {
			v[k] = x
		}
		v.Set(field, bad)
		if resp, _ := player.post("/p/mine/edit", v); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("a bad %s: %d", field, resp.StatusCode)
		}
	}
	if resp, body := player.post("/p/mine/edit", func() url.Values {
		v := url.Values{}
		for k, x := range edit {
			v[k] = x
		}
		v.Set("name", "name  THEIRS")
		return v
	}()); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Name not available") {
		// "Name theirs" is the other project's name, and spacing and case do not matter.
		t.Errorf("taking another's name: %d", resp.StatusCode)
	}

	// A moderator hides it; its owner can still edit the texts but cannot list it again.
	if resp, _ := staff.post("/p/mine/state", url.Values{"state": {"hidden"}, "reason": {"under review"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("hide: %d", resp.StatusCode)
	}
	edit.Set("state", "listed")
	edit.Set("summary", "Edited while hidden.")
	if resp, _ := player.post("/p/mine/edit", edit); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("edit while hidden: %d", resp.StatusCode)
	}
	p, _ = a.store.Project(ctx, "mine")
	if p.State != catalog.StateHidden || p.Summary != "Edited while hidden." {
		t.Errorf("owner listed a hidden project, or the edit was lost: %+v", p)
	}
	if resp, _ := anon.get("/p/mine"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("hidden project is public: %d", resp.StatusCode)
	}
	if _, body := player.get("/p/mine/edit"); !strings.Contains(body, "a moderator hid this project") {
		t.Errorf("the owner is not told why the state is locked")
	}
	// Staff can set any state.
	edit.Set("state", "hidden")
	edit.Del("csrf") // post fills in the poster's own
	if resp, _ := staff.post("/p/mine/edit", edit); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("staff edit: %d", resp.StatusCode)
	}
	log, _ := a.store.AuditLog(ctx, 200, 0)
	var found bool
	for _, e := range log {
		if e.Action == "project.edit" && strings.Contains(e.Detail, "summary") {
			found = true
			if strings.Contains(e.Detail, "Edited while hidden") {
				t.Errorf("the text itself is in the audit log: %q", e.Detail)
			}
		}
	}
	if !found {
		t.Error("no project.edit in the audit log")
	}
	if _, body := player.get("/p/mine"); !strings.Contains(body, "/p/mine/edit") {
		t.Errorf("owner's project page lacks the Edit link")
	}
}

// --- Mail to authors (spec 3.1) -----------------------------------------------------

type sentMail struct{ to, subject, body string }

type fakeMailer struct {
	mu   sync.Mutex
	sent []sentMail
}

func (f *fakeMailer) Send(_ context.Context, to, subject, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentMail{to, subject, body})
	return nil
}

func (f *fakeMailer) take() []sentMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

func TestNoticesToAuthors(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	a.srvr.reportLimit = ratelimit.New(6000, 1000)
	mailer := &fakeMailer{}
	a.srvr.mailer = mailer
	staff, player, other, anon := a.browser(), a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	other.signIn("other", a.other, "o-2") // its email is not verified
	other.enrol("o-2")
	createFieldKit(t, player, "listed")
	if resp, _ := other.post("/projects", url.Values{"id": {"second"}, "name": {"Second"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("second project: %d", resp.StatusCode)
	}

	wait := func() []sentMail { a.srvr.Wait(); return mailer.take() }
	if resp, body := player.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", "release"), map[string]string{"terms": "on"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", resp.StatusCode, body)
	}
	got := wait()
	if len(got) != 1 || got[0].to != "p7@example.org" || !strings.Contains(got[0].subject, "waiting for a moderator") || !strings.Contains(got[0].body, "first release") || !strings.Contains(got[0].body, a.cfg.BaseURL+"/p/bezgelor-field-kit/v/1.1.14") {
		t.Fatalf("held notice: %+v", got)
	}
	v114, _ := catalog.ParseVersion("1.1.14")
	rel, _ := a.store.Release(context.Background(), "bezgelor-field-kit", v114)
	staff.post("/staff/queue/"+strconv.FormatInt(rel.ID, 10), url.Values{"action": {"approve"}})
	if got := wait(); len(got) != 1 || got[0].to != "p7@example.org" || !strings.Contains(got[0].subject, "approved and published") {
		t.Fatalf("approval notice: %+v", got)
	}
	player.upload("bezgelor-field-kit", fieldKitZip(t, "1.2.0", "beta"), nil)
	wait()
	v120, _ := catalog.ParseVersion("1.2.0")
	rel2, _ := a.store.Release(context.Background(), "bezgelor-field-kit", v120)
	staff.post("/staff/queue/"+strconv.FormatInt(rel2.ID, 10), url.Values{"action": {"reject"}, "reason": {"ships a binary"}})
	if got := wait(); len(got) != 1 || !strings.Contains(got[0].subject, "rejected") || !strings.Contains(got[0].body, "Reason: ships a binary") {
		t.Fatalf("rejection notice: %+v", got)
	}
	staff.post("/p/bezgelor-field-kit/v/1.1.14/withdraw", url.Values{"reason": {"crashes on load"}})
	if got := wait(); len(got) != 1 || !strings.Contains(got[0].subject, "withdrawn") || !strings.Contains(got[0].body, "crashes on load") {
		t.Fatalf("withdrawal notice: %+v", got)
	}

	// The owner hears that a report was filed, not who filed it or what a claim says.
	anon.post("/p/bezgelor-field-kit/claim", url.Values{"name": {"A. Writer"}, "contact": {"writer@example.org"}, "detail": {"The icon is my artwork, see example.org."}, "signature": {"A. Writer"}, "good_faith": {"on"}, "accurate": {"on"}})
	got = wait()
	if len(got) != 1 || got[0].to != "p7@example.org" || !strings.Contains(got[0].subject, "a report was filed") || !strings.Contains(got[0].body, "copyright claim") ||
		strings.Contains(got[0].body, "writer@example.org") || strings.Contains(got[0].body, "artwork") {
		t.Fatalf("report notice: %+v", got)
	}
	// An address no provider vouched for gets nothing.
	anon.post("/p/second/report", url.Values{"kind": {"broken"}, "detail": {"does not load for me"}})
	if got := wait(); len(got) != 0 {
		t.Errorf("mail to an unverified address: %+v", got)
	}
}

// --- What only an admin may do ------------------------------------------------------

func TestUnpublishedProjectLimit(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	admin, mod, author := a.browser(), a.browser(), a.browser()
	admin.signInStaff()
	author.signIn("stub", a.stub, "player-7")
	author.enrol("player-7")
	mod.signIn("other", a.other, "o-1")
	mod.enrol("o-1")
	if err := a.store.GrantRole(ctx, mod.viewer().User.ID, catalog.RoleModerate, admin.viewer().User.ID); err != nil {
		t.Fatal(err)
	}
	uid := author.viewer().User.ID
	id := strconv.FormatInt(uid, 10)
	path := "/staff/users/" + id + "/draft-limit"
	for _, b := range []*browser{mod, author} {
		if _, body := b.get("/u/" + id); strings.Contains(body, path) {
			t.Error("non-admin saw override")
		}
		if r, _ := b.post(path, url.Values{"action": {"lift"}, "reason": {"test"}}); r.StatusCode != http.StatusForbidden {
			t.Errorf("non-admin override: %d", r.StatusCode)
		}
	}
	if r, _ := admin.post(path, url.Values{"action": {"lift"}}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("missing reason: %d", r.StatusCode)
	}
	create := func(name string, want int) {
		t.Helper()
		r, body := author.post("/projects", url.Values{"id": {name}, "name": {name}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}})
		if r.StatusCode != want {
			t.Fatalf("create %s: %d", name, r.StatusCode)
		}
		if want == 422 && !strings.Contains(body, "10 unpublished projects") {
			t.Error("missing limit guidance")
		}
	}
	for i := 0; i < 10; i++ {
		create("draft-"+strconv.Itoa(i), 303)
	}
	create("overflow", 422)
	change := func(action string) {
		t.Helper()
		if _, body := admin.get("/u/" + id); !strings.Contains(body, path) || !strings.Contains(body, `value="`+action+`"`) {
			t.Fatalf("missing admin control for %s", action)
		}
		if r, _ := admin.post(path, url.Values{"action": {action}, "reason": {"reviewed work"}}); r.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %d", action, r.StatusCode)
		}
		log, err := a.store.AuditLog(ctx, 1, 0)
		if err != nil || len(log) != 1 || log[0].Action != "user.draft-limit."+action || log[0].Target != "user:"+id || log[0].Detail != "reviewed work" {
			t.Fatalf("audit: %v %v", log, err)
		}
	}
	change("lift")
	create("overflow", 303)
	if p, err := a.store.Project(ctx, "overflow"); err != nil || p.State != catalog.StateDraft || author.viewer().Staff {
		t.Fatal("limit exemption bypassed first review or granted staff access")
	}
	change("restore")
	create("another", 422)
	if _, err := a.store.Project(ctx, "overflow"); err != nil {
		t.Fatal(err)
	}
}

func TestAdminBansAndOwners(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	admin, mod, player, other, anon := a.browser(), a.browser(), a.browser(), a.browser(), a.browser()
	admin.signInStaff()
	adminUser := admin.viewer().User
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	playerUser := player.viewer().User
	other.signIn("other", a.other, "o-2")
	other.enrol("o-2")
	otherUser := other.viewer().User
	// A moderator who is not an admin.
	mod.signIn("other", a.other, "o-1")
	mod.enrol("o-1")
	modUser := mod.viewer().User
	if err := a.store.GrantRole(ctx, modUser.ID, catalog.RoleModerate, adminUser.ID); err != nil {
		t.Fatal(err)
	}
	createFieldKit(t, player, "listed")
	id := func(u catalog.User) string { return strconv.FormatInt(u.ID, 10) }

	ban := func(b *browser, user catalog.User, action, reason string) *http.Response {
		resp, _ := b.post("/staff/users/"+id(user)+"/ban", url.Values{"action": {action}, "reason": {reason}})
		return resp
	}
	if resp := ban(mod, otherUser, "ban", "spam"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a moderator banning: %d", resp.StatusCode)
	}
	if resp := ban(player, otherUser, "ban", "spam"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a player banning: %d", resp.StatusCode)
	}
	if resp := ban(admin, otherUser, "ban", ""); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("banning without a reason: %d", resp.StatusCode)
	}
	if resp := ban(admin, adminUser, "ban", "oops"); resp.StatusCode != http.StatusConflict {
		t.Errorf("an admin banning themselves: %d", resp.StatusCode)
	}
	if resp := ban(admin, modUser, "ban", "x"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("banning a moderator: %d", resp.StatusCode) // a moderator is not an admin
	}
	if err := a.store.SetBanned(ctx, modUser.ID, false); err != nil {
		t.Fatal(err)
	}
	if resp := ban(admin, otherUser, "ban", "spam"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("ban: %d", resp.StatusCode)
	}
	if resp, _ := other.get("/projects/new"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("a banned account is still signed in: %d", resp.StatusCode)
	}
	if resp, _ := anon.get("/u/" + id(otherUser)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a banned author's page is public: %d", resp.StatusCode)
	}
	if resp, body := admin.get("/u/" + id(otherUser)); resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="banned"`) {
		t.Errorf("the admin cannot see the banned account: %d", resp.StatusCode)
	}
	if resp := ban(admin, otherUser, "unban", "mistake"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("unban: %d", resp.StatusCode)
	}
	if u, _ := a.store.User(ctx, otherUser.ID); u.Banned {
		t.Error("still banned")
	}

	// Owners.
	owners := func(b *browser, action string, user catalog.User) *http.Response {
		resp, _ := b.post("/p/bezgelor-field-kit/owners", url.Values{"action": {action}, "user": {id(user)}, "reason": {"handover"}})
		return resp
	}
	if resp := owners(player, "add", otherUser); resp.StatusCode != http.StatusForbidden {
		t.Errorf("an owner adding an owner: %d", resp.StatusCode)
	}
	if resp := owners(mod, "add", otherUser); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a moderator adding an owner: %d", resp.StatusCode)
	}
	if resp, _ := other.get("/p/bezgelor-field-kit/edit"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a stranger editing: %d", resp.StatusCode)
	}
	if resp := owners(admin, "add", otherUser); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add owner: %d", resp.StatusCode)
	}
	if resp, _ := other.get("/p/bezgelor-field-kit/edit"); resp.StatusCode != http.StatusOK {
		t.Errorf("the new owner cannot edit: %d", resp.StatusCode)
	}
	if resp := owners(admin, "remove", playerUser); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove owner: %d", resp.StatusCode)
	}
	if resp, _ := player.get("/p/bezgelor-field-kit/edit"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a removed owner can still edit: %d", resp.StatusCode)
	}
	if resp := owners(admin, "remove", otherUser); resp.StatusCode != http.StatusConflict {
		t.Errorf("removing the last owner: %d", resp.StatusCode)
	}
	if resp, _ := admin.post("/p/bezgelor-field-kit/owners", url.Values{"action": {"add"}, "user": {"99999"}, "reason": {"x"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("adding no one: %d", resp.StatusCode)
	}
	log, _ := a.store.AuditLog(ctx, 100, 0)
	seen := map[string]bool{}
	for _, e := range log {
		seen[e.Action] = true
	}
	for _, want := range []string{"user.ban", "user.unban", "project.owner.add", "project.owner.remove"} {
		if !seen[want] {
			t.Errorf("audit log lacks %s", want)
		}
	}
}

func TestNewProjectsStayDraftsUntilFirstRelease(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	player := a.browser()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	player.post("/projects", url.Values{"id": {"fresh"}, "name": {"Fresh"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}})
	p, err := a.store.Project(context.Background(), "fresh")
	if err != nil || p.State != catalog.StateDraft {
		t.Fatalf("a new author's project: %v, %v", p.State, err)
	}
	if _, body := player.get("/p/fresh/edit"); !strings.Contains(body, "Only you, other owners and staff") || strings.Contains(body, `<select id="state"`) {
		t.Error("edit offers visibility changes before approval")
	}
	for _, state := range []string{"listed", "archived"} {
		resp, body := player.post("/p/fresh/edit", url.Values{"name": {"Fresh"}, "license": {"MIT"}, "state": {state}})
		if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "first release has been approved") {
			t.Errorf("%s before approval: %d", state, resp.StatusCode)
		}
	}
	anon := a.browser()
	for _, path := range []string{"/p/fresh", "/api/v1/projects/fresh"} {
		if resp, _ := anon.get(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("anonymous %s: %d", path, resp.StatusCode)
		}
	}
	for _, path := range []string{"/projects", "/api/v1/projects", "/u/" + itoa(player.viewer().User.ID)} {
		if resp, body := anon.get(path); resp.StatusCode != http.StatusOK || strings.Contains(body, "Fresh") {
			t.Errorf("draft leaked or error at %s: %d", path, resp.StatusCode)
		}
	}
}

// fakeForge is a Forgejo that keeps repositories and whether each is private.
type fakeForge struct {
	archived map[string]bool
	mu       sync.Mutex
	private  map[string]bool
	down     bool
	deleted  []string
	users    map[string]map[string]any // handle: what DRED sent to make it
	collab   map[string]bool           // "repo/handle"
	banned   map[string]bool
}

func (f *fakeForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down || r.Header.Get("Authorization") != "token forge-admin" {
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	var raw map[string]any
	json.NewDecoder(r.Body).Decode(&raw)
	b, _ := json.Marshal(raw)
	var in struct {
		Name    string `json:"name"`
		Private *bool  `json:"private"`
	}
	json.Unmarshal(b, &in)
	if f.users == nil {
		f.users, f.collab, f.banned = map[string]map[string]any{}, map[string]bool{}, map[string]bool{}
	}
	switch {
	case r.Method == "GET" && strings.HasPrefix(path, "/users/"):
		if f.users[strings.TrimPrefix(path, "/users/")] == nil {
			http.NotFound(w, r)
		}
	case r.Method == "POST" && path == "/admin/users":
		f.users[raw["username"].(string)] = raw
		w.WriteHeader(http.StatusCreated)
	case r.Method == "PATCH" && strings.HasPrefix(path, "/admin/users/"):
		f.banned[strings.TrimPrefix(path, "/admin/users/")] = raw["prohibit_login"] == true
	case strings.Contains(path, "/collaborators/"):
		repo, h, _ := strings.Cut(strings.TrimPrefix(path, "/repos/projects/"), "/collaborators/")
		if f.users[h] == nil {
			http.NotFound(w, r)
			return
		}
		f.collab[repo+"/"+h] = r.Method == "PUT"
		w.WriteHeader(http.StatusNoContent)
	case path == "/orgs/projects":
	case r.Method == "POST" && path == "/orgs/projects/repos":
		if _, ok := f.private[in.Name]; ok {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.private[in.Name] = *in.Private
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"full_name":"projects/%s","default_branch":"main"}`, in.Name)
	case strings.HasPrefix(path, "/repos/projects/"):
		name := strings.TrimPrefix(path, "/repos/projects/")
		if _, ok := f.private[name]; !ok {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case "PATCH":
			if in.Private != nil {
				f.private[name] = *in.Private
			}
			if v, ok := raw["archived"].(bool); ok {
				if f.archived == nil {
					f.archived = map[string]bool{}
				}
				f.archived[name] = v
			}
			fallthrough
		case "GET":
			json.NewEncoder(w).Encode(map[string]any{"full_name": "projects/" + name, "archived": f.archived[name], "private": f.private[name]})
		case "DELETE":
			delete(f.private, name)
			f.deleted = append(f.deleted, name)
		}
	default:
		http.NotFound(w, r)
	}
}

// seen reads what the forge was told, under its lock.
func (f *fakeForge) seen(fn func(f *fakeForge)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeForge) state(name string) (private, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	private, ok = f.private[name]
	return
}

func TestProjectsOnTheForge(t *testing.T) {
	ctx := context.Background()
	ff := &fakeForge{private: map[string]bool{"taken": false}}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects"}
	})
	player, staff, anon := a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	mk := func(b *browser, id, host string) (*http.Response, string) {
		return b.post("/projects", url.Values{"id": {id}, "name": {"Name " + id}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}, "host": {host}})
	}

	if _, body := player.get("/projects/new"); !strings.Contains(body, `name="host" value="forge"`) || !strings.Contains(body, fs.URL) {
		t.Errorf("the form offers the forge:\n%s", body)
	}
	// A new author's project is a draft, so its repository starts private.
	if resp, body := mk(player, "mine", "forge"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create on the forge: %d\n%s", resp.StatusCode, body)
	}
	if private, ok := ff.state("mine"); !ok || !private {
		t.Errorf("a draft's repository: made %v, private %v", ok, private)
	}
	if p, _ := a.store.Project(ctx, "mine"); p.ForgeRepo != "projects/mine" {
		t.Errorf("recorded repo: %q", p.ForgeRepo)
	}
	if _, body := player.get("/p/mine"); !strings.Contains(body, `href="`+fs.URL+`/projects/mine"`) {
		t.Errorf("the page links the repository")
	}
	// Staff list at once, so the repository is public; hiding the project hides it.
	if resp, _ := mk(staff, "theirs", "forge"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("staff create: %d", resp.StatusCode)
	}
	if private, _ := ff.state("theirs"); private {
		t.Errorf("a listed project's repository is private")
	}
	if resp, _ := staff.post("/p/theirs/state", url.Values{"state": {"hidden"}, "reason": {"spam"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("hide: %d", resp.StatusCode)
	}
	if private, _ := ff.state("theirs"); !private {
		t.Errorf("a hidden project's repository is still public")
	}
	if resp, _ := staff.post("/p/theirs/state", url.Values{"state": {"listed"}, "reason": {"cleared"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("list: %d", resp.StatusCode)
	}
	if private, _ := ff.state("theirs"); private {
		t.Errorf("a listed-again project's repository stays private")
	}
	// Not on the forge: no repository.
	if resp, _ := mk(player, "plain", ""); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create elsewhere: %d", resp.StatusCode)
	}
	if _, ok := ff.state("plain"); ok {
		t.Errorf("a repository was made for a project not on the forge")
	}
	// A name the forge already has is refused, and no project is made.
	if resp, body := mk(player, "taken", "forge"); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "on the forge already") {
		t.Errorf("taken on the forge: %d", resp.StatusCode)
	}
	if _, err := a.store.Project(ctx, "taken"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("a project was made without its repository: %v", err)
	}
	// A refused project takes its new repository with it.
	if resp, _ := mk(player, "plain", "forge"); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("an id in use: %d", resp.StatusCode)
	}
	if _, ok := ff.state("plain"); ok || len(ff.deleted) != 1 || ff.deleted[0] != "plain" {
		t.Errorf("the repository of a refused project stays: %v", ff.deleted)
	}
	// The forge down: nothing is made, and the author is told.
	ff.mu.Lock()
	ff.down = true
	ff.mu.Unlock()
	if resp, body := mk(player, "later", "forge"); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "forge is not answering") {
		t.Errorf("forge down: %d", resp.StatusCode)
	}
	if _, err := a.store.Project(ctx, "later"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("a project was made while the forge was down")
	}
	if _, body := anon.get("/projects/new"); strings.Contains(body, `name="host"`) {
		t.Errorf("anonymous sees the form")
	}
}

func TestForgeSignIn(t *testing.T) {
	ctx := context.Background()
	ff := &fakeForge{private: map[string]bool{}}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	secret := strings.Repeat("k", 40)
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.DataDir = t.TempDir()
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects", ClientSecret: secret, SourceName: "DRED", SourceID: 7}
	})
	player, admin, anon := a.browser(), a.browser(), a.browser()
	admin.signInStaff()
	callback := fs.URL + "/user/oauth2/DRED/callback"
	verifier := auth.NewVerifier()
	authz := "/oauth/authorize?" + url.Values{"client_id": {"forge"}, "redirect_uri": {callback}, "response_type": {"code"}, "scope": {"openid profile"},
		"state": {"st-1"}, "nonce": {"n-1"}, "code_challenge": {auth.Challenge(verifier)}, "code_challenge_method": {"S256"}}.Encode()

	_, body := anon.get("/.well-known/openid-configuration")
	var disc map[string]any
	if json.Unmarshal([]byte(body), &disc); disc["issuer"] != a.srv.URL || disc["token_endpoint"] != a.srv.URL+"/oauth/token" {
		t.Fatalf("discovery: %s", body)
	}
	if resp, _ := anon.get(authz); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/signin?return=") {
		t.Errorf("anonymous: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := anon.get(strings.Replace(authz, url.QueryEscape(callback), url.QueryEscape("https://evil.example/cb"), 1)); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a foreign redirect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	// 2-step first, then a handle, then the code.
	player.signIn("stub", a.stub, "player-7")
	if resp, _ := player.get(authz); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "/account/2fa") {
		t.Errorf("without 2-step: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	player.enrol("player-7")
	resp, _ := player.get(authz)
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/account/handle?return=") {
		t.Fatalf("without a handle: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	for h, want := range map[string]int{"admin": 422, "Caps": 422, "a--b": 422, "projects": 422, "x": 422} {
		if resp, _ := player.post("/account/handle", url.Values{"handle": {h}, "return": {authz}}); resp.StatusCode != want {
			t.Errorf("handle %q: %d", h, resp.StatusCode)
		}
	}
	if resp, _ := player.post("/account/handle", url.Values{"handle": {"player-seven"}, "return": {authz}}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != authz {
		t.Fatalf("choose a handle: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := player.post("/account/handle", url.Values{"handle": {"another-one"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("a second handle: %d", resp.StatusCode)
	}
	pu, _ := a.store.UserByHandle(ctx, "player-seven")
	var made map[string]any
	ff.seen(func(f *fakeForge) { made = f.users["player-seven"] })
	if made == nil || made["login_name"] != strconv.FormatInt(pu.ID, 10) || made["source_id"] != float64(7) || strings.Contains(fmt.Sprint(made["email"]), "p7@") {
		t.Errorf("forge account: %v", made)
	}
	resp, _ = player.get(authz)
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(loc.String(), callback+"?") || loc.Query().Get("state") != "st-1" || loc.Query().Get("code") == "" {
		t.Fatalf("code: %d %s", resp.StatusCode, loc)
	}
	code := loc.Query().Get("code")

	token := func(code, user, pass, verifier string) (*http.Response, map[string]any) {
		form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {callback}, "code_verifier": {verifier}}
		req, _ := http.NewRequest("POST", a.srv.URL+"/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(user, pass)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}
	if resp, _ := token(code, "forge", "wrong", verifier); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a wrong secret: %d", resp.StatusCode)
	}
	if resp, _ := token(code, "forge", secret, auth.NewVerifier()); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a wrong PKCE verifier: %d", resp.StatusCode)
	}
	// The failed tries used the code up: a fresh one.
	resp, _ = player.get(authz)
	loc, _ = url.Parse(resp.Header.Get("Location"))
	code = loc.Query().Get("code")
	resp, out := token(code, "forge", secret, verifier)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("token: %d %v %v", resp.StatusCode, resp.Header, out)
	}
	if resp, _ := token(code, "forge", secret, verifier); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a code used twice: %d", resp.StatusCode)
	}
	// The ID token verifies against DRED's published key.
	_, jwksBody := anon.get("/oauth/jwks")
	var set jose.JSONWebKeySet
	if err := json.Unmarshal([]byte(jwksBody), &set); err != nil || len(set.Keys) != 1 || !set.Keys[0].IsPublic() {
		t.Fatalf("jwks: %v %s", err, jwksBody)
	}
	tok, err := jwt.ParseSigned(out["id_token"].(string), []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := tok.Claims(set.Keys[0].Key, &claims); err != nil {
		t.Fatalf("signature: %v", err)
	}
	if claims["iss"] != a.srv.URL || claims["aud"] != "forge" || claims["sub"] != strconv.FormatInt(pu.ID, 10) || claims["nonce"] != "n-1" || claims["preferred_username"] != "player-seven" {
		t.Errorf("claims: %v", claims)
	}
	req, _ := http.NewRequest("GET", a.srv.URL+"/oauth/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+out["access_token"].(string))
	uresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var info map[string]any
	json.NewDecoder(uresp.Body).Decode(&info)
	uresp.Body.Close()
	if info["sub"] != claims["sub"] || info["nickname"] != "player-seven" {
		t.Errorf("userinfo: %v", info)
	}

	// Owners are collaborators on their forge repositories; a removed one is not.
	if resp, _ := player.post("/projects", url.Values{"id": {"forged"}, "name": {"Forged"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}, "host": {"forge"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	collab := func(k string) (v bool) { ff.seen(func(f *fakeForge) { v = f.collab[k] }); return }
	if !collab("forged/player-seven") {
		t.Errorf("the owner is not a collaborator")
	}
	adminUser, _ := a.store.UserByIdentity(ctx, "stub", "staff-1")
	// A native mirror belongs to its upstream. Neither a handover nor a later
	// sign-in should give the listing owner write access to the mirror.
	mirror := catalog.Project{ID: "mirror", Name: "Mirror", Kind: catalog.KindNative, State: catalog.StateListed,
		Repo: "https://github.com/Maker/mirror", ForgeRepo: "projects/mirror", CreatedAt: a.now(), UpdatedAt: a.now()}
	if err := a.store.CreateProject(ctx, mirror, []int64{adminUser.ID}); err != nil {
		t.Fatal(err)
	}
	if resp, _ := admin.post("/p/mirror/owners", url.Values{"action": {"add"}, "user": {strconv.FormatInt(pu.ID, 10)}, "reason": {"handover"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add mirror owner: %d", resp.StatusCode)
	}
	if collab("mirror/player-seven") {
		t.Error("mirror owner was given write access")
	}
	if err := a.srvr.ensureForgeAccount(ctx, pu); err != nil {
		t.Fatal(err)
	}
	if collab("mirror/player-seven") || !collab("forged/player-seven") {
		t.Error("forge sign-in should grant write access only to hosted repositories")
	}
	if resp, _ := admin.post("/p/forged/owners", url.Values{"action": {"add"}, "user": {strconv.FormatInt(adminUser.ID, 10)}, "reason": {"help"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add owner: %d", resp.StatusCode)
	}
	if resp, _ := admin.post("/p/forged/owners", url.Values{"action": {"remove"}, "user": {strconv.FormatInt(pu.ID, 10)}, "reason": {"handover"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove owner: %d", resp.StatusCode)
	}
	if collab("forged/player-seven") {
		t.Errorf("a removed owner is still a collaborator")
	}
	// A ban stops forge sign-in too.
	if resp, _ := admin.post("/staff/users/"+strconv.FormatInt(pu.ID, 10)+"/ban", url.Values{"action": {"ban"}, "reason": {"spam"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("ban: %d", resp.StatusCode)
	}
	var banned bool
	ff.seen(func(f *fakeForge) { banned = f.banned["player-seven"] })
	if !banned {
		t.Errorf("the forge account can still sign in")
	}
	if resp, _ := token(code, "forge", secret, verifier); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("after the ban: %d", resp.StatusCode)
	}
}

// buildForge is a fakeForge that also answers what builds need: the builder
// repository, the webhook, tags, compare, files, archives and dispatch.
type buildForge struct {
	*fakeForge
	workflows map[string]string // builder repository files, by name
	hookURL   string
	signed    bool
	signer    string // the verified key's account address
	onMain    bool
	inputs    []map[string]string
	// Mirrors: what was asked to be mirrored, syncs, and tags not (yet) there.
	migrated []map[string]any
	syncs    int
	missing  map[string]bool
}

func (f *buildForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	f.mu.Lock()
	if r.Header.Get("Authorization") != "token forge-admin" {
		f.mu.Unlock()
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	var raw map[string]any
	reply := func(status int, body string) {
		f.mu.Unlock()
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
	// A project repository's sub-path: tags, compare, files, archives.
	repo, sub, _ := strings.Cut(strings.TrimPrefix(path, "/repos/projects/"), "/")
	if !strings.HasPrefix(path, "/repos/projects/") {
		repo, sub = "", ""
	}
	switch {
	case path == "/orgs/dred-ci" || path == "/repos/dred-ci/builder":
		reply(http.StatusOK, `{}`)
	case strings.HasPrefix(path, "/repos/dred-ci/builder/contents/"):
		name := strings.TrimPrefix(path, "/repos/dred-ci/builder/contents/.forgejo/workflows/")
		if f.workflows == nil {
			f.workflows = map[string]string{}
		}
		if r.Method == "GET" {
			if f.workflows[name] == "" {
				reply(http.StatusNotFound, `{}`)
				return
			}
			reply(http.StatusOK, `{"sha":"s1","content":"`+base64.StdEncoding.EncodeToString([]byte(f.workflows[name]))+`"}`)
			return
		}
		json.NewDecoder(r.Body).Decode(&raw)
		data, _ := base64.StdEncoding.DecodeString(raw["content"].(string))
		f.workflows[name] = string(data)
		reply(http.StatusCreated, `{}`)
	case path == "/orgs/projects/hooks":
		if r.Method == "GET" {
			reply(http.StatusOK, `[]`)
			return
		}
		json.NewDecoder(r.Body).Decode(&raw)
		f.hookURL = raw["config"].(map[string]any)["url"].(string)
		reply(http.StatusCreated, `{}`)
	case path == "/repos/migrate":
		json.NewDecoder(r.Body).Decode(&raw)
		f.migrated = append(f.migrated, raw)
		f.private[raw["repo_name"].(string)] = raw["private"] == true
		reply(http.StatusCreated, fmt.Sprintf(`{"full_name":"projects/%s","default_branch":"main"}`, raw["repo_name"]))
	case sub == "mirror-sync":
		f.syncs++
		reply(http.StatusOK, `{}`)
	case repo != "" && sub == "" && r.Method == "GET":
		reply(http.StatusOK, `{"full_name":"projects/`+repo+`","default_branch":"main"}`)
	case strings.HasPrefix(sub, "tags/") && f.missing[strings.TrimPrefix(sub, "tags/")]:
		reply(http.StatusNotFound, `{}`)
	case strings.HasPrefix(sub, "tags/"):
		tag := strings.TrimPrefix(sub, "tags/")
		reply(http.StatusOK, `{"name":"`+tag+`","id":"tagobj-`+tag+`","commit":{"sha":"commit-`+tag+`"}}`)
	case strings.HasPrefix(sub, "git/tags/"):
		reply(http.StatusOK, fmt.Sprintf(`{"verification":{"verified":%v,"reason":"gpg.error.not_signed_commit","signer":{"email":%q}}}`, f.signed, f.signer))
	case sub == "commits":
		page := []string{}
		if f.onMain && r.URL.Query().Get("page") == "1" {
			page = append(page, `{"sha":"commit-`+r.URL.Query().Get("sha")+`"}`, `{"sha":"commit-v1.0.0"}`, `{"sha":"commit-v1.1.0"}`)
		}
		reply(http.StatusOK, "["+strings.Join(page, ",")+"]")
	case strings.HasPrefix(sub, "compare/"):
		n := 1
		if f.onMain {
			n = 0
		}
		reply(http.StatusOK, fmt.Sprintf(`{"total_commits":%d}`, n))
	case repo == "kit" && sub == "releases/tags/v1.0.0":
		reply(http.StatusOK, `{"tag_name":"v1.0.0","body":"**Improved** quest tracking."}`)
	case repo == "kit" && sub == "raw/toc.xml":
		reply(http.StatusOK, `<Addon Name="Kit" Version="1.0.0" APIVersion="16"/>`)
	case strings.HasPrefix(sub, "archive/"):
		reply(http.StatusOK, "source of "+strings.TrimPrefix(sub, "archive/"))
	case strings.HasPrefix(path, "/repos/dred-ci/builder/actions/workflows/") && strings.HasSuffix(path, "/dispatches"):
		var in struct {
			Inputs map[string]string `json:"inputs"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		in.Inputs["(workflow)"] = strings.TrimSuffix(strings.TrimPrefix(path, "/repos/dred-ci/builder/actions/workflows/"), "/dispatches")
		f.inputs = append(f.inputs, in.Inputs)
		reply(http.StatusCreated, fmt.Sprintf(`{"id":%d}`, 40+len(f.inputs)))
	default:
		f.mu.Unlock()
		f.fakeForge.ServeHTTP(w, r)
	}
}

func TestForgeBuilds(t *testing.T) {
	ctx := context.Background()
	ff := &buildForge{fakeForge: &fakeForge{private: map[string]bool{}}, onMain: true}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	secret := strings.Repeat("h", 40)
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects", HookSecret: secret, BuildOrg: "dred-ci", BuildLabel: "dred-build", NativeLabel: "dred-native"}
	})
	player, anon := a.browser(), a.browser()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	if resp, _ := player.post("/account/handle", url.Values{"handle": {"maker"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("handle: %d", resp.StatusCode)
	}
	if resp, _ := player.post("/account/terms", url.Values{"terms": {"on"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("terms: %d", resp.StatusCode)
	}
	if resp, body := player.post("/projects", url.Values{"id": {"kit"}, "name": {"Kit"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"draft"}, "host": {"forge"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d\n%s", resp.StatusCode, body)
	}
	ff.mu.Lock()
	workflow, native, hookURL := ff.workflows["build.yml"], ff.workflows["native-meson-mingw64.yml"], ff.hookURL
	ff.mu.Unlock()
	if !strings.Contains(workflow, "runs-on: dred-build") || !strings.Contains(workflow, "TOKEN: ${{ inputs.token }}") || strings.Contains(workflow, "%!") {
		t.Errorf("the build workflow:\n%s", workflow)
	}
	if !strings.Contains(native, "runs-on: dred-native") || !strings.Contains(native, "meson test -C build") || strings.Contains(native, "%!") {
		t.Errorf("the native workflow:\n%s", native)
	}
	if hookURL != a.srv.URL+"/hooks/forge" {
		t.Errorf("hook: %q", hookURL)
	}

	deliver := func(event, sig string, ev map[string]any) (*http.Response, string) {
		body, _ := json.Marshal(ev)
		if sig == "" {
			m := hmac.New(sha256.New, []byte(secret))
			m.Write(body)
			sig = "sha256=" + hex.EncodeToString(m.Sum(nil))
		}
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/hooks/forge", bytes.NewReader(body))
		req.Header.Set("X-Forgejo-Event", event)
		req.Header.Set("X-Hub-Signature-256", sig)
		return anon.do(req)
	}
	push := func(tag, pusher string) map[string]any {
		return map[string]any{"ref": "refs/tags/" + tag, "after": "0123abcd", "pusher": map[string]any{"login": pusher},
			"repository": map[string]any{"full_name": "projects/kit", "name": "kit", "default_branch": "main"}}
	}
	type reply struct {
		Build   int64  `json:"build"`
		Release string `json:"release"`
		State   string `json:"state"`
		Skipped string `json:"skipped"`
		Error   string `json:"error"`
	}
	read := func(body string) (r reply) { json.Unmarshal([]byte(body), &r); return }

	if resp, _ := deliver("push", "sha256=00", push("v1.0.0", "maker")); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad signature: %d", resp.StatusCode)
	}
	if resp, _ := deliver("issues", "", push("v1.0.0", "maker")); resp.StatusCode != http.StatusAccepted {
		t.Errorf("another event: %d", resp.StatusCode)
	}
	branch := push("v1.0.0", "maker")
	branch["ref"] = "refs/heads/main"
	if resp, _ := deliver("push", "", branch); resp.StatusCode != http.StatusAccepted {
		t.Errorf("a branch push: %d", resp.StatusCode)
	}
	if resp, body := deliver("push", "", push("v1.0.0", "maker")); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(read(body).Error, "not signed") {
		t.Errorf("an unsigned tag: %d %s", resp.StatusCode, body)
	}
	// Signed, but with a key on an account that cannot publish the project.
	other, err := a.store.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "Other", CreatedAt: time.Now()}, catalog.Identity{Provider: "stub", Subject: "player-8", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetHandle(ctx, other.ID, "other"); err != nil {
		t.Fatal(err)
	}
	fu, _ := url.Parse(fs.URL)
	noreply := "@users.noreply." + fu.Hostname()
	for _, signer := range []string{"other" + noreply, "maker@example.org", ""} {
		ff.mu.Lock()
		ff.signed, ff.signer = true, signer
		ff.mu.Unlock()
		if resp, body := deliver("push", "", push("v1.0.0", "maker")); resp.StatusCode != http.StatusForbidden || !strings.Contains(read(body).Error, "signed by") {
			t.Errorf("signed by %q: %d %s", signer, resp.StatusCode, body)
		}
	}
	ff.mu.Lock()
	ff.signer = "maker" + noreply
	ff.mu.Unlock()
	if resp, body := deliver("push", "", push("v1.0.0", "stranger")); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a tag pushed by someone who cannot publish: %d %s", resp.StatusCode, body)
	}
	ff.mu.Lock()
	ff.onMain = false
	ff.mu.Unlock()
	if resp, body := deliver("push", "", push("v1.0.0", "maker")); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(read(body).Error, "not on main") {
		t.Errorf("a tag off the default branch: %d %s", resp.StatusCode, body)
	}
	ff.mu.Lock()
	ff.onMain = true
	ff.mu.Unlock()
	resp, body := deliver("push", "", push("v1.0.0", "maker"))
	b1 := read(body)
	if resp.StatusCode != http.StatusCreated || b1.Build == 0 || b1.State != "queued" {
		t.Fatalf("a signed tag on main: %d %s", resp.StatusCode, body)
	}
	if resp, body := deliver("push", "", push("v1.0.0", "maker")); resp.StatusCode != http.StatusOK || read(body).Skipped == "" {
		t.Errorf("the same tag again: %d %s", resp.StatusCode, body)
	}
	ff.mu.Lock()
	in := ff.inputs[0]
	ff.mu.Unlock()
	if in["folder"] != "Kit" || in["dred"] != a.srv.URL || in["build"] != strconv.FormatInt(b1.Build, 10) || len(in["token"]) < 32 {
		t.Fatalf("dispatch inputs: %v", in)
	}
	if b, _ := a.store.Build(ctx, b1.Build); b.RunID != 41 || b.CommitSHA != "commit-v1.0.0" || b.Version != "1.0.0" {
		t.Errorf("recorded build: %+v", b)
	}

	job := func(method, path, token string, form map[string]string, file []byte) (*http.Response, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range form {
			mw.WriteField(k, v)
		}
		if file != nil {
			fw, _ := mw.CreateFormFile("file", "release.zip")
			fw.Write(file)
		}
		mw.Close()
		req, _ := http.NewRequest(method, a.srv.URL+path, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return anon.do(req)
	}
	src := fmt.Sprintf("/forge/builds/%d/source", b1.Build)
	res := fmt.Sprintf("/forge/builds/%d/result", b1.Build)
	zip1 := addonZip(t, zipEntry{"Kit/toc.xml", `<Addon Name="Kit" Version="1.0.0" APIVersion="16"/>`}, zipEntry{"Kit/Kit.lua", "-- kit"})
	for _, tok := range []string{"", "wrong"} {
		if resp, _ := job("GET", src, tok, nil, nil); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("source with token %q: %d", tok, resp.StatusCode)
		}
	}
	if resp, _ := job("GET", "/forge/builds/999/source", in["token"], nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("another build's path: %d", resp.StatusCode)
	}
	if resp, _ := job("POST", res, in["token"], nil, zip1); resp.StatusCode != http.StatusConflict {
		t.Errorf("a result before the source: %d", resp.StatusCode)
	}
	resp, body = job("GET", src, in["token"], nil, nil)
	if resp.StatusCode != http.StatusOK || body != "source of commit-v1.0.0.tar.gz" || resp.Header.Get("X-DRED-Source-SHA256") == "" {
		t.Fatalf("source: %d %q", resp.StatusCode, body)
	}
	resp, body = job("POST", res, in["token"], map[string]string{"log": "built"}, zip1)
	if r := read(body); resp.StatusCode != http.StatusCreated || r.State != "succeeded" || r.Release != "1.0.0" {
		t.Fatalf("result: %d %s", resp.StatusCode, body)
	}
	b, _ := a.store.Build(ctx, b1.Build)
	if b.State != catalog.BuildSucceeded || b.ReleaseID == 0 || b.SourceSHA256 != sha256Hex("source of commit-v1.0.0.tar.gz") || b.FinishedAt.IsZero() {
		t.Errorf("finished build: %+v", b)
	}
	rels, _ := a.store.Releases(ctx, "kit", false)
	if len(rels) != 1 || rels[0].Changelog != "**Improved** quest tracking." || rels[0].UploadedBy != player.viewer().User.ID || !strings.Contains(rels[0].SourceURL, "/projects/kit/src/commit/commit-v1.0.0") {
		t.Errorf("the release: %+v", rels)
	}
	if resp, _ := job("GET", src, in["token"], nil, nil); resp.StatusCode != http.StatusGone {
		t.Errorf("the token after the build: %d", resp.StatusCode)
	}
	// The release says what it was built from, and its log is there for whoever can see it.
	if _, body := player.get("/p/kit/v/1.0.0"); !strings.Contains(body, `id="build"`) || !strings.Contains(body, fs.URL+"/projects/kit/commit/commit-v1.0.0") ||
		!strings.Contains(body, sha256Hex("source of commit-v1.0.0.tar.gz")) || !strings.Contains(body, "<strong>Improved</strong> quest tracking.") || strings.Contains(body, "GitHub release") {
		t.Errorf("the release page does not show its build:\n%s", body)
	}
	if resp, body := player.get("/p/kit/v/1.0.0/build.log"); resp.StatusCode != http.StatusOK || body != "built" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("build log: %d %q", resp.StatusCode, body)
	}
	if resp, _ := anon.get("/p/kit/v/1.0.0/build.log"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a draft's build log for anyone: %d", resp.StatusCode)
	}

	// A failed build keeps its log and publishes nothing.
	if resp, body := deliver("push", "", push("v1.0.1", "maker")); resp.StatusCode != http.StatusCreated {
		t.Fatalf("second tag: %d %s", resp.StatusCode, body)
	}
	ff.mu.Lock()
	in2 := ff.inputs[1]
	ff.mu.Unlock()
	job("GET", "/forge/builds/"+in2["build"]+"/source", in2["token"], nil, nil)
	if resp, body := job("POST", "/forge/builds/"+in2["build"]+"/result", in2["token"], map[string]string{"failed": "1", "log": "make: error"}, nil); resp.StatusCode != http.StatusOK || read(body).State != "failed" {
		t.Errorf("failed build: %d %s", resp.StatusCode, body)
	}
	id2, _ := strconv.ParseInt(in2["build"], 10, 64)
	if b, _ := a.store.Build(ctx, id2); b.State != catalog.BuildFailed || b.LogSHA256 == "" || b.ReleaseID != 0 {
		t.Errorf("failed build record: %+v", b)
	}
	if rels, _ := a.store.Releases(ctx, "kit", false); len(rels) != 1 {
		t.Errorf("a failed build published: %d releases", len(rels))
	}
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func pngWithText(t *testing.T, w, h int, text string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	// A tEXt chunk after IHDR (8-byte signature, then 25 bytes of IHDR).
	chunk := func(typ string, body []byte) []byte {
		var c bytes.Buffer
		binary.Write(&c, binary.BigEndian, uint32(len(body)))
		c.WriteString(typ)
		c.Write(body)
		binary.Write(&c, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), body...)))
		return c.Bytes()
	}
	out := append([]byte{}, data[:33]...)
	out = append(out, chunk("tEXt", []byte("Comment\x00"+text))...)
	return append(out, data[33:]...)
}

func TestScreenshots(t *testing.T) {
	a := newApp(t, nil)
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	for _, id := range []string{"shown", "hush"} {
		state := map[string]string{"shown": "listed", "hush": "draft"}[id]
		if resp, _ := staff.post("/projects", url.Values{"id": {id}, "name": {"Name " + id}, "kind": {"addon"}, "license": {"MIT"}, "state": {state}}); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("create %s: %d", id, resp.StatusCode)
		}
	}
	add := func(b *browser, project string, data []byte, caption string) (*http.Response, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		mw.WriteField("csrf", b.csrf())
		mw.WriteField("caption", caption)
		if data != nil {
			fw, _ := mw.CreateFormFile("file", "shot.png")
			fw.Write(data)
		}
		mw.Close()
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/p/"+project+"/screenshots", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		return b.do(req)
	}

	if _, body := anon.get("/p/shown"); !strings.Contains(body, `<a href="#description">Overview</a><a href="#versions">Versions</a>`) || strings.Contains(body, `id="screenshots"`) || strings.Contains(body, `/static/gallery.js`) {
		t.Error("an empty Gallery should be hidden")
	}
	secret := "taken at 51.5N 0.1W"
	if resp, body := add(staff, "shown", pngWithText(t, 64, 48, secret), "The bar"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add: %d\n%s", resp.StatusCode, body)
	}
	var jbuf bytes.Buffer
	jpeg.Encode(&jbuf, image.NewRGBA(image.Rect(0, 0, 32, 32)), nil)
	exif := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x1A}, []byte("Exif\x00\x00GPS 51.5N 0.1W....")...)
	withExif := append(exif, jbuf.Bytes()[2:]...)
	if resp, body := add(staff, "shown", withExif, ""); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add jpeg: %d\n%s", resp.StatusCode, body)
	}
	shots, _ := a.store.Screenshots(context.Background(), "shown")
	if len(shots) != 2 || shots[0].Ext != ".png" || shots[0].Width != 64 || shots[0].Caption != "The bar" || shots[1].Ext != ".jpg" {
		t.Fatalf("stored: %+v", shots)
	}
	// The landing page shows the first picture of a listed project, and nothing of a draft.
	if _, body := anon.get("/"); !strings.Contains(body, `class="slide"`) || !strings.Contains(body, shots[0].SHA256) || strings.Contains(body, shots[1].SHA256) || strings.Contains(body, "/p/hush") {
		t.Errorf("landing page gallery:\n%s", body)
	}
	for _, sc := range shots {
		resp, body := anon.get(screenshotPath(sc))
		if resp.StatusCode != http.StatusOK || strings.Contains(body, "51.5N") || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
			t.Errorf("%s: %d, cache %q, metadata kept %v", sc.Ext, resp.StatusCode, resp.Header.Get("Cache-Control"), strings.Contains(body, "51.5N"))
		}
	}
	if _, body := anon.get("/p/shown"); !strings.Contains(body, `<img src="`+screenshotPath(shots[0])+`" width="64" height="48" alt="The bar"`) {
		t.Errorf("the project page does not show it:\n%s", body)
	} else if !strings.Contains(body, `<a href="#description">Overview</a><a href="#screenshots">Gallery</a><a href="#versions">Versions</a>`) {
		t.Error("the Gallery link should follow Overview")
	} else if !strings.Contains(body, `<a href="`+screenshotPath(shots[0])+`"`) ||
		!strings.Contains(body, `<dialog class="viewer"`) || !strings.Contains(body, `aria-label="Close screenshot"`) ||
		!strings.Contains(body, `src="/static/gallery.js"`) {
		t.Error("expected a screenshot viewer with a direct image link as fallback")
	}
	if _, body := anon.get("/api/v1/projects/shown"); !strings.Contains(body, `"url": "`+a.srv.URL+screenshotPath(shots[0])+`"`) {
		t.Errorf("the API does not list it:\n%s", body)
	}

	// Refused: not an image, a header claiming a huge picture, a long caption, someone else's project.
	huge := pngWithText(t, 8, 8, "x")
	binary.BigEndian.PutUint32(huge[16:], 100000)
	binary.BigEndian.PutUint32(huge[20:], 100000)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	for name, c := range map[string]struct {
		data    []byte
		caption string
		want    int
	}{
		"not an image":  {[]byte("GIF89a not really"), "", http.StatusUnprocessableEntity},
		"one byte over": {make([]byte, maxScreenshotBytes+1), "", http.StatusRequestEntityTooLarge},
		"huge":          {huge, "", http.StatusUnprocessableEntity},
		"no file":       {nil, "", http.StatusUnprocessableEntity},
		"long caption":  {pngWithText(t, 4, 4, ""), strings.Repeat("c", 201), http.StatusUnprocessableEntity},
	} {
		if resp, body := add(staff, "shown", c.data, c.caption); resp.StatusCode != c.want {
			t.Errorf("%s: %d\n%s", name, resp.StatusCode, body)
		}
	}
	player := a.browser()
	player.signIn("stub", a.stub, "player-7")
	if resp, _ := add(player, "shown", pngWithText(t, 4, 4, ""), ""); resp.StatusCode == http.StatusSeeOther {
		t.Errorf("a stranger added a screenshot")
	}
	for i := 0; i < 6; i++ {
		add(staff, "shown", pngWithText(t, 4+i, 4, ""), "")
	}
	if resp, _ := add(staff, "shown", pngWithText(t, 20, 4, ""), ""); resp.StatusCode != http.StatusConflict {
		t.Errorf("a ninth screenshot: %d", resp.StatusCode)
	}

	// A draft's screenshots are for its owners and staff only.
	add(staff, "hush", pngWithText(t, 5, 5, ""), "")
	hush, _ := a.store.Screenshots(context.Background(), "hush")
	if resp, _ := anon.get(screenshotPath(hush[0])); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a draft's screenshot for anyone: %d", resp.StatusCode)
	}
	if resp, _ := staff.get(screenshotPath(hush[0])); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Errorf("a draft's screenshot for staff: %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	if resp, _ := anon.get("/p/shown/s/" + hush[0].SHA256 + hush[0].Ext); resp.StatusCode != http.StatusNotFound {
		t.Errorf("another project's screenshot through a public one: %d", resp.StatusCode)
	}

	// Removing one.
	if resp, _ := staff.post(fmt.Sprintf("/p/shown/screenshots/%d/delete", shots[0].ID), url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: %d", resp.StatusCode)
	}
	if resp, _ := anon.get(screenshotPath(shots[0])); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a removed screenshot is served: %d", resp.StatusCode)
	}
	if resp, _ := staff.post(fmt.Sprintf("/p/shown/screenshots/%d/delete", hush[0].ID), url.Values{}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("removing another project's screenshot: %d", resp.StatusCode)
	}
}

func TestProjectPicture(t *testing.T) {
	a := newApp(t, nil)
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	for id, state := range map[string]string{"shown": "listed", "hush": "draft"} {
		if resp, _ := staff.post("/projects", url.Values{"id": {id}, "name": {"Name " + id}, "kind": {"addon"}, "license": {"MIT"}, "state": {state}}); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("create %s: %d", id, resp.StatusCode)
		}
	}
	send := func(b *browser, project, csrf string, data []byte) (*http.Response, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		mw.WriteField("csrf", csrf)
		if data != nil {
			fw, _ := mw.CreateFormFile("file", "pic.png")
			fw.Write(data)
		}
		mw.Close()
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/p/"+project+"/picture", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		return b.do(req)
	}
	icon := func(id string) string {
		p, err := a.store.Project(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return iconPath(p)
	}

	// Refused, and nothing stored.
	for name, data := range map[string][]byte{"not an image": []byte("GIF89a no"), "too small": pngWithText(t, 300, 63, ""), "too wide": pngWithText(t, 4097, 64, ""), "no file": nil} {
		if resp, body := send(staff, "shown", staff.csrf(), data); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `id="set-picture"`) {
			t.Errorf("%s: %d\n%s", name, resp.StatusCode, body)
		}
	}
	if resp, _ := send(staff, "shown", "wrong", pngWithText(t, 64, 64, "")); resp.StatusCode != http.StatusForbidden {
		t.Errorf("without the form's token: %d", resp.StatusCode)
	}
	player := a.browser()
	player.signIn("stub", a.stub, "player-7")
	if resp, _ := send(player, "shown", player.csrf(), pngWithText(t, 64, 64, "")); resp.StatusCode == http.StatusSeeOther {
		t.Errorf("a stranger set a picture")
	}
	if got := icon("shown"); got != "" {
		t.Fatalf("a refused picture is stored: %s", got)
	}

	// A wide one: red at the sides, which are cut, around a half green, half clear middle.
	wide := image.NewNRGBA(image.Rect(0, 0, 1200, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 1200; x++ {
			switch {
			case x < 300 || x >= 900:
				wide.Set(x, y, color.NRGBA{R: 255, A: 255})
			case x < 600:
				wide.Set(x, y, color.NRGBA{G: 200, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, wide)
	if resp, body := send(staff, "shown", staff.csrf(), buf.Bytes()); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("set: %d\n%s", resp.StatusCode, body)
	}
	path := icon("shown")
	resp, body := anon.get(path)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("served: %d %v", resp.StatusCode, resp.Header)
	}
	got, err := png.Decode(strings.NewReader(body))
	if err != nil || got.Bounds().Dx() != 256 || got.Bounds().Dy() != 256 {
		t.Fatalf("stored: %v %v", got, err)
	}
	for x, want := range map[int]color.NRGBA{0: {G: 200, A: 255}, 120: {G: 200, A: 255}, 136: {}, 255: {}} {
		if c := color.NRGBAModel.Convert(got.At(x, 128)); c != want {
			t.Errorf("pixel %d: %v, want %v", x, c, want)
		}
	}

	// Lists, the page and the API show it; one without keeps its letter.
	for _, page := range []string{"/projects", "/p/shown"} {
		if _, body := anon.get(page); !strings.Contains(body, `<img src="`+path+`" alt=""`) {
			t.Errorf("%s does not show it:\n%s", page, body)
		}
	}
	for _, page := range []string{"/api/v1/projects", "/api/v1/projects/shown"} {
		if _, body := anon.get(page); !strings.Contains(body, `"icon": "`+a.srv.URL+path+`"`) {
			t.Errorf("%s does not give it:\n%s", page, body)
		}
	}
	if _, body := staff.get("/p/hush"); !strings.Contains(body, `<div class="ic big" aria-hidden="true">N</div>`) {
		t.Errorf("no letter without a picture:\n%s", body)
	}

	// A draft's is for its owners and staff, and no project serves another's.
	send(staff, "hush", staff.csrf(), pngWithText(t, 100, 80, ""))
	hush := icon("hush")
	if resp, _ := anon.get(hush); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a draft's picture for anyone: %d", resp.StatusCode)
	}
	if resp, _ := staff.get(hush); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Errorf("a draft's picture for staff: %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	if resp, _ := anon.get(strings.Replace(hush, "/hush/", "/shown/", 1)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("another project's picture through a public one: %d", resp.StatusCode)
	}

	// Removing it.
	if resp, _ := staff.post("/p/shown/picture/delete", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: %d", resp.StatusCode)
	}
	if resp, _ := anon.get(path); icon("shown") != "" || resp.StatusCode != http.StatusNotFound {
		t.Errorf("a removed picture is served: %d", resp.StatusCode)
	}
}

func TestDependentsAndDeletion(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	mailer := &fakeMailer{}
	a.srvr.mailer = mailer
	wait := func() []sentMail { a.srvr.Wait(); return mailer.take() }
	staff, player, anon := a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	libZip := func(v string) []byte {
		return addonZip(t, zipEntry{"Lib/toc.xml", `<Addon Name="Lib" Version="` + v + `" APIVersion="16"/>`}, zipEntry{"Lib/Lib.lua", "-- lib " + v})
	}
	if resp, _ := staff.post("/projects", url.Values{"id": {"lib"}, "name": {"Lib"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("lib: %d", resp.StatusCode)
	}
	for _, v := range []string{"1.0.0", "1.0.1"} {
		if resp, body := staff.upload("lib", libZip(v), nil); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("lib %s: %d %s", v, resp.StatusCode, body)
		}
	}
	if resp, _ := player.post("/projects", url.Values{"id": {"consumer"}, "name": {"Consumer"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"draft"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("consumer: %d", resp.StatusCode)
	}
	consumer := addonZip(t, zipEntry{"Consumer/toc.xml", `<Addon Name="Consumer" Version="2.0.0" APIVersion="16"/>`},
		zipEntry{"Consumer/dred.json", `{"id":"consumer","version":"2.0.0","dependencies":[{"id":"lib","version":"1.0.0","type":"required"}]}`})
	if resp, body := player.upload("consumer", consumer, map[string]string{"terms": "on"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("consumer upload: %d %s", resp.StatusCode, body)
	}
	v200, _ := catalog.ParseVersion("2.0.0")
	crel, _ := a.store.Release(ctx, "consumer", v200)
	staff.post("/staff/queue/"+strconv.FormatInt(crel.ID, 10), url.Values{"action": {"approve"}})
	wait()

	// Withdrawing lib 1.0.0 tells Consumer's owner, naming the release that needs it.
	staff.post("/p/lib/v/1.0.0/withdraw", url.Values{"reason": {"corrupts saved settings"}})
	var dep *sentMail
	for _, m := range wait() {
		if m.to == "p7@example.org" {
			dep = &m
		}
	}
	if dep == nil || !strings.Contains(dep.subject, "a dependency of Consumer was withdrawn") || !strings.Contains(dep.body, "Lib 1.0.0, which Consumer 2.0.0 depends on, was withdrawn") ||
		!strings.Contains(dep.body, "Reason: corrupts saved settings") {
		t.Fatalf("dependency notice: %+v", dep)
	}

	// Deletion: admins only, for law or malware, confirmed by typing the version.
	v101, _ := catalog.ParseVersion("1.0.1")
	rel, _ := a.store.Release(ctx, "lib", v101)
	del := func(b *browser, vals url.Values) *http.Response {
		resp, _ := b.post("/p/lib/v/1.0.1/delete", vals)
		return resp
	}
	if resp := del(player, url.Values{"grounds": {"law"}, "reason": {"x"}, "confirm": {"1.0.1"}}); resp.StatusCode == http.StatusSeeOther {
		t.Errorf("a player deleted a release")
	}
	for name, vals := range map[string]url.Values{
		"no grounds":    {"reason": {"court order"}, "confirm": {"1.0.1"}},
		"bad grounds":   {"grounds": {"dislike"}, "reason": {"court order"}, "confirm": {"1.0.1"}},
		"no reason":     {"grounds": {"law"}, "confirm": {"1.0.1"}},
		"not confirmed": {"grounds": {"law"}, "reason": {"court order"}, "confirm": {"1.0.0"}},
	} {
		if resp := del(staff, vals); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	if _, err := a.blobs.Open(rel.FileSHA256, ".zip"); err != nil {
		t.Fatalf("the file is gone before the deletion: %v", err)
	}
	if resp := del(staff, url.Values{"grounds": {"law"}, "reason": {"court order 24-123"}, "confirm": {"1.0.1"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if _, err := a.blobs.Open(rel.FileSHA256, ".zip"); err == nil {
		t.Errorf("the file is still stored")
	}
	if got, _ := a.store.Release(ctx, "lib", v101); got.State != catalog.ReleaseDeleted || got.WithdrawnReason != "Removed for legal reasons: court order 24-123" {
		t.Errorf("record: %+v", got)
	}
	if resp, body := anon.get("/p/lib/v/1.0.1"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="deleted"`) || !strings.Contains(body, "Removed for legal reasons: court order 24-123") {
		t.Errorf("the release page: %d\n%s", resp.StatusCode, body)
	}
	if resp, _ := anon.get("/p/lib/v/1.0.1/download"); resp.StatusCode != http.StatusGone {
		t.Errorf("download of a deleted release: %d", resp.StatusCode)
	}
	if resp := del(staff, url.Values{"grounds": {"malware"}, "reason": {"again"}, "confirm": {"1.0.1"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("deleting twice: %d", resp.StatusCode)
	}
	if resp, _ := staff.upload("lib", libZip("1.0.1"), nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("a deleted version used again: %d", resp.StatusCode)
	}
	if _, err := a.blobs.Open(rel.FileSHA256, ".zip"); err == nil {
		t.Errorf("the refused upload stored the deleted file again")
	}
	// The same file is refused on another project too: it was removed for law.
	if resp, _ := staff.post("/projects", url.Values{"id": {"lib-copy"}, "name": {"Lib Copy"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("lib-copy: %d", resp.StatusCode)
	}
	if resp, body := staff.upload("lib-copy", libZip("1.0.1"), nil); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "not accepted again") {
		t.Errorf("the deleted file on another project: %d", resp.StatusCode)
	}
	if _, body := staff.get("/staff/audit"); !strings.Contains(body, "release.delete") {
		t.Errorf("the deletion is not audited")
	}
}

// --- Native client mods built by DRED (spec 1.4) ----------------------------------

func TestNativeBuilds(t *testing.T) {
	ctx := context.Background()
	ff := &buildForge{fakeForge: &fakeForge{private: map[string]bool{}}, onMain: true, signed: true}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	secret := strings.Repeat("n", 40)
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects", HookSecret: secret, BuildOrg: "dred-ci", BuildLabel: "dred-build", NativeLabel: "dred-native"}
	})
	player, staff, anon := a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	player.post("/account/handle", url.Values{"handle": {"maker"}})
	player.post("/account/terms", url.Values{"terms": {"on"}})
	fu, _ := url.Parse(fs.URL)
	ff.mu.Lock()
	ff.signer = "maker@users.noreply." + fu.Hostname()
	ff.mu.Unlock()

	// Kept on the forge, a native mod is built by DRED: no author's page needed, not a discovery listing.
	if resp, body := player.post("/projects", url.Values{"id": {"shades"}, "name": {"Shades"}, "kind": {"native"}, "license": {"MIT"}, "state": {"draft"}, "host": {"forge"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d\n%s", resp.StatusCode, body)
	}
	p, err := a.store.Project(ctx, "shades")
	if err != nil || p.Discovery || p.ForgeRepo != "projects/shades" {
		t.Fatalf("project: %+v %v", p, err)
	}
	deliver := func(tag string) (int, map[string]any) {
		body, _ := json.Marshal(map[string]any{"ref": "refs/tags/" + tag, "after": "0123abcd", "pusher": map[string]any{"login": "maker"},
			"repository": map[string]any{"full_name": "projects/shades", "name": "shades", "default_branch": "main"}})
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(body)
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/hooks/forge", bytes.NewReader(body))
		req.Header.Set("X-Forgejo-Event", "push")
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
		resp, out := anon.do(req)
		var r map[string]any
		json.Unmarshal([]byte(out), &r)
		return resp.StatusCode, r
	}
	if code, r := deliver("v0.1.0"); code != http.StatusUnprocessableEntity || !strings.Contains(fmt.Sprint(r["error"]), "has not yet set how") {
		t.Fatalf("a tag before the build settings: %d %v", code, r)
	}

	// The settings are for moderators.
	settings := func() url.Values {
		return url.Values{"recipe": {"meson-mingw64"}, "client_build": {"16042"}, "files": {"build/version.dll -> version.dll\nbuild/settings.ini -> wsmod/settings.ini"}}
	}
	if resp, _ := player.post("/p/shades/native", settings()); resp.StatusCode != http.StatusForbidden {
		t.Errorf("an owner setting the build: %d", resp.StatusCode)
	}
	if _, body := player.get("/p/shades/edit"); strings.Contains(body, `id="native-form"`) {
		t.Errorf("the owner sees the build settings form")
	}
	if _, body := staff.get("/p/shades/edit"); !strings.Contains(body, `id="native-form"`) || !strings.Contains(body, "Nothing is set yet") {
		t.Errorf("staff do not see the build settings form")
	}
	for _, files := range []string{"../etc/passwd -> version.dll", "build/a.dll -> a.dll\nbuild/b.dll -> A.DLL", "build/a.dll", "build/my file.dll -> x.dll", ""} {
		bad := url.Values{"recipe": {"meson-mingw64"}, "client_build": {"16042"}, "files": {files}}
		if resp, _ := staff.post("/p/shades/native", bad); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("files %q: %d", files, resp.StatusCode)
		}
	}
	if resp, _ := staff.post("/p/shades/native", url.Values{"recipe": {"make-anything"}, "client_build": {"16042"}, "files": {"a -> b"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("an unknown recipe: %d", resp.StatusCode)
	}
	if resp, body := staff.post("/p/shades/native", settings()); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("settings: %d %s", resp.StatusCode, body)
	}

	job := func(method, path, token string, form map[string]string, file []byte) (*http.Response, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range form {
			mw.WriteField(k, v)
		}
		if file != nil {
			fw, _ := mw.CreateFormFile("file", "release.zip")
			fw.Write(file)
		}
		mw.Close()
		req, _ := http.NewRequest(method, a.srv.URL+path, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		return anon.do(req)
	}
	// build pushes tag, plays the job with the built tree, and returns the job's reply.
	build := func(tag string, entries ...zipEntry) (int, string) {
		code, r := deliver(tag)
		if code != http.StatusCreated {
			t.Fatalf("tag %s: %d %v", tag, code, r)
		}
		id := int64(r["build"].(float64))
		ff.mu.Lock()
		in := ff.inputs[len(ff.inputs)-1]
		ff.mu.Unlock()
		if in["(workflow)"] != "native-meson-mingw64.yml" || in["version"] != strings.TrimPrefix(tag, "v") || in["files"] != "build/version.dll build/settings.ini" || in["folder"] != "" {
			t.Fatalf("dispatch: %v", in)
		}
		job("GET", fmt.Sprintf("/forge/builds/%d/source", id), in["token"], nil, nil)
		resp, body := job("POST", fmt.Sprintf("/forge/builds/%d/result", id), in["token"], map[string]string{"log": "meson ok"}, addonZip(t, entries...))
		return resp.StatusCode, body
	}
	dll, ini := "MZ the mod", "[ssao]\nenabled=1\n"
	if code, body := build("v0.1.0", zipEntry{"build/version.dll", dll}, zipEntry{"build/settings.ini", ini}, zipEntry{"build/junk.o", "not declared"}); code != http.StatusCreated {
		t.Fatalf("first build: %d %s", code, body)
	}
	v010, _ := catalog.ParseVersion("0.1.0")
	rel, err := a.store.Release(ctx, "shades", v010)
	if err != nil || rel.State != catalog.ReleaseHeld || rel.HoldReason != nativeHold || rel.ClientBuild != 16042 || rel.FileName != "shades-0.1.0-win64.zip" {
		t.Fatalf("native release: %+v %v", rel, err)
	}
	want := []catalog.ReleaseFile{{Name: "version.dll", SHA256: sha256Hex(dll), Size: int64(len(dll))}, {Name: "wsmod/settings.ini", SHA256: sha256Hex(ini), Size: int64(len(ini))}}
	if len(rel.Files) != 2 || rel.Files[0] != want[0] || rel.Files[1] != want[1] {
		t.Errorf("files: %+v", rel.Files)
	}
	f, err := a.srvr.blobs.Open(rel.FileSHA256, ".zip")
	if err != nil {
		t.Fatal(err)
	}
	packed, _ := io.ReadAll(f)
	f.Close()
	zr, _ := zip.NewReader(bytes.NewReader(packed), int64(len(packed)))
	var names []string
	for _, e := range zr.File {
		names = append(names, e.Name)
	}
	if strings.Join(names, ",") != "version.dll,wsmod/settings.ini" {
		t.Errorf("the release zip holds %v", names)
	}

	// The reviewer reads the whole source of a first release, then approves it.
	if _, body := staff.get("/staff/queue"); !strings.Contains(body, "A first release: read the whole source") || !strings.Contains(body, "wsmod/settings.ini") || !strings.Contains(body, sha256Hex(dll)) {
		t.Errorf("queue for a first native release: %s", body)
	}
	if resp, body := staff.post("/staff/queue/"+strconv.FormatInt(rel.ID, 10), url.Values{"action": {"approve"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve: %d %s", resp.StatusCode, body)
	} else if _, body := staff.get(resp.Header.Get("Location")); !strings.Contains(body, `id="approved"`) || !strings.Contains(body, "shades 0.1.0</a> is approved and public") {
		t.Errorf("the queue does not say it was approved: %s", body)
	}
	if _, body := staff.get("/staff/queue?approved=shades&version=9.9.9"); strings.Contains(body, `id="approved"`) {
		t.Error("the queue says a release that is not there was approved")
	}
	if _, body := anon.get("/p/shades"); !strings.Contains(body, "client build 16042") || !strings.Contains(body, "<td>16042</td>") || strings.Contains(body, "<th>API</th>") {
		t.Errorf("the project's page does not name the client build: %s", body)
	}
	if _, body := anon.get("/p/shades/v/0.1.0"); !strings.Contains(body, `id="native-files"`) || !strings.Contains(body, "Runs native code") ||
		!strings.Contains(body, "16042") || !strings.Contains(body, "wsmod/settings.ini") || strings.Contains(body, "Addon files") || strings.Contains(body, "Client API") {
		t.Errorf("release page: %s", body)
	}
	_, body := anon.get("/api/v1/projects/shades/releases/0.1.0")
	var api struct {
		ClientBuild int `json:"client_build"`
		Files       []struct {
			Name, SHA256 string
			Size         int64
		} `json:"files"`
	}
	if json.Unmarshal([]byte(body), &api); api.ClientBuild != 16042 || len(api.Files) != 2 || api.Files[0].SHA256 != sha256Hex(dll) {
		t.Errorf("API: %s", body)
	}

	// The desktop app sends the same API filter for a search and for Discover.
	for _, tt := range []struct {
		query string
		want  int
	}{
		{"page=1&q=ShAdEs&sort=updated&api=16", 1},
		{"q=shades&api=16&kind=addon", 0},
		{"q=shades&api=15", 0},
		{"sort=downloads&api=16", 1},
		{"sort=updated&api=16", 1},
		{"q=other&api=16", 0},
	} {
		var list struct {
			Projects []apiProject
			Total    int
		}
		apiGet(t, anon, "/api/v1/projects?"+tt.query, http.StatusOK, &list)
		if list.Total != tt.want || len(list.Projects) != tt.want || (tt.want == 1 && list.Projects[0].ID != "shades") {
			t.Errorf("search %s: got %+v, want %d matches", tt.query, list, tt.want)
		}
	}

	// A component still installs through the ordinary signed release URL.
	if err := a.store.SetComponent(ctx, "shades", &catalog.ComponentRules{Linux: true}); err != nil {
		t.Fatal(err)
	}
	if resp, _ := anon.get("/p/shades/v/0.1.0"); resp.StatusCode != 404 {
		t.Error("component version visible separately")
	}
	if resp, body := anon.get("/p/shades/v/0.1.0/download"); resp.StatusCode != 200 || body != string(packed) {
		t.Error("component download changed or blocked", resp.StatusCode)
	}
	if err := a.store.SetComponent(ctx, "shades", nil); err != nil {
		t.Fatal(err)
	}

	// The next release is reviewed as a diff from the last one published.
	if code, body := build("v0.2.0", zipEntry{"build/version.dll", dll + " v2"}, zipEntry{"build/settings.ini", ini}); code != http.StatusCreated {
		t.Fatalf("second build: %d %s", code, body)
	}
	if _, body := staff.get("/staff/queue"); !strings.Contains(body, fs.URL+"/projects/shades/compare/v0.1.0...v0.2.0") {
		t.Errorf("queue for a later native release: %s", body)
	}
	// A build that leaves out a declared file is refused.
	if code, body := build("v0.3.0", zipEntry{"build/version.dll", dll}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "did not produce build/settings.ini") {
		t.Errorf("a build missing a file: %d %s", code, body)
	}
	// Both private alerts point back to the right change, even after a failure.
	var alerts []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Content string }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		alerts = append(alerts, payload.Content)
		w.WriteHeader(204)
	}))
	a.srvr.cfg.Announce.ModerationWebhook = hook.URL
	err = a.srvr.deliverAlerts(ctx)
	hook.Close()
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(alerts, "\n")
	for _, part := range []string{nativeHold, "compare/v0.1.0...v0.2.0", "/staff/queue?project=shades&version=0.2.0#held-", "Build failed", "compare/v0.1.0...v0.3.0", "/p/shades/edit#native"} {
		if !strings.Contains(text, part) {
			t.Errorf("private alerts missing %q: %s", part, text)
		}
	}
	// Never uploaded by hand.
	if resp, _ := player.get("/p/shades/upload"); resp.StatusCode != http.StatusConflict {
		t.Errorf("upload page of a native mod: %d", resp.StatusCode)
	}
}

// --- Mirrors of outside repositories (spec 7.1) -----------------------------------

func TestMirrors(t *testing.T) {
	ctx := context.Background()
	ff := &buildForge{fakeForge: &fakeForge{private: map[string]bool{}}, onMain: true, missing: map[string]bool{}}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	secret := strings.Repeat("m", 40)
	a := newApp(t, func(c *config.Config) {
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects", HookSecret: secret, BuildOrg: "dred-ci", BuildLabel: "dred-build",
			NativeLabel: "dred-native", MirrorHosts: []string{"github.com"}}
	})
	defer func(d time.Duration) { mirrorWait = d }(mirrorWait)
	mirrorWait = 50 * time.Millisecond
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	if resp, body := staff.post("/projects", url.Values{"id": {"shadows"}, "name": {"Shadows"}, "kind": {"native"}, "license": {"MIT"}, "state": {"listed"},
		"external_url": {"https://example.org/shadows"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create the listing: %d %s", resp.StatusCode, body)
	}
	if _, body := staff.get("/p/shadows/edit"); !strings.Contains(body, `id="mirror"`) || !strings.Contains(body, "This is a discovery listing") {
		t.Errorf("the listing's edit page does not offer the mirror")
	}
	settings := func(mirror string) url.Values {
		return url.Values{"recipe": {"meson-mingw64"}, "client_build": {"16042"}, "files": {"build/version.dll -> version.dll"}, "mirror": {mirror}}
	}
	for _, bad := range []string{"", "https://example.org/a/b", "https://github.com/only-owner", "ftp://github.com/a/b", "https://user@github.com/a/b"} {
		if resp, _ := staff.post("/p/shadows/native", settings(bad)); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("mirror %q: %d", bad, resp.StatusCode)
		}
	}
	if resp, body := staff.post("/p/shadows/native", settings("https://github.com/Maker/shadows.git")); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("mirror and save: %d %s", resp.StatusCode, body)
	}
	p, _ := a.store.Project(ctx, "shadows")
	if p.Discovery || p.Repo != "https://github.com/Maker/shadows" || p.ForgeRepo != "projects/shadows" {
		t.Fatalf("the listing after mirroring: %+v", p)
	}
	ff.mu.Lock()
	m := ff.migrated[0]
	ff.mu.Unlock()
	if m["clone_addr"] != "https://github.com/Maker/shadows.git" || m["mirror"] != true || m["service"] != "git" || m["repo_owner"] != "projects" || m["private"] != false {
		t.Errorf("migrate: %v", m)
	}
	if _, body := staff.get("/p/shadows/edit"); !strings.Contains(body, `id="build-tag"`) || strings.Contains(body, `id="mirror"`) || !strings.Contains(body, "A mirror of") {
		t.Errorf("the mirrored project's edit page: no build form")
	}

	inputs := func() []map[string]string {
		ff.mu.Lock()
		defer ff.mu.Unlock()
		return append([]map[string]string(nil), ff.inputs...)
	}
	if resp, _ := staff.post("/p/shadows/native/build", url.Values{"tag": {"latest"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("a tag that is not a version: %d", resp.StatusCode)
	}
	if resp, _ := staff.post("/p/shadows/native/build", url.Values{"tag": {"v1.0.0"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("build tag: %d", resp.StatusCode)
	}
	a.srvr.Wait()
	in := inputs()
	if len(in) != 1 || in[0]["(workflow)"] != "native-meson-mingw64.yml" || in[0]["version"] != "1.0.0" || ff.syncs != 1 {
		t.Fatalf("the mirror build: %v, %d syncs", in, ff.syncs)
	}
	if b, _ := a.store.Builds(ctx, "shadows", 5); len(b) != 1 || b[0].Tag != "v1.0.0" || b[0].CommitSHA != "commit-v1.0.0" {
		t.Errorf("builds: %+v", b)
	}
	// A tag the mirror does not have, after syncing: refused, and the audit log says why.
	ff.mu.Lock()
	ff.missing["v2.0.0"] = true
	ff.mu.Unlock()
	staff.post("/p/shadows/native/build", url.Values{"tag": {"v2.0.0"}})
	a.srvr.Wait()
	if _, body := staff.get("/staff/audit"); !strings.Contains(body, "tag v2.0.0 is not in https://github.com/Maker/shadows") {
		t.Errorf("the missing tag is not in the audit log")
	}
	// Off the default branch: refused.
	ff.mu.Lock()
	ff.onMain = false
	ff.mu.Unlock()
	staff.post("/p/shadows/native/build", url.Values{"tag": {"v1.2.0"}})
	a.srvr.Wait()
	ff.mu.Lock()
	ff.onMain = true
	ff.mu.Unlock()
	if len(inputs()) != 1 {
		t.Errorf("a tag off the default branch was built")
	}

	// The forge's own push hook for a mirror starts nothing: DRED builds mirrors when it syncs them.
	body, _ := json.Marshal(map[string]any{"ref": "refs/tags/v1.3.0", "after": "0123abcd", "pusher": map[string]any{"login": "x"},
		"repository": map[string]any{"full_name": "projects/shadows", "name": "shadows", "default_branch": "main"}})
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/hooks/forge", bytes.NewReader(body))
	req.Header.Set("X-Forgejo-Event", "push")
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	if resp, out := anon.do(req); resp.StatusCode != http.StatusAccepted || !strings.Contains(out, "a mirror of") {
		t.Errorf("forge push for a mirror: %d %s", resp.StatusCode, out)
	}

	// A release webhook from the source repository builds its tag.
	if resp, _ := staff.post("/p/shadows/hook", url.Values{"action": {"create"}}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/p/shadows/edit#native" {
		t.Fatalf("hook setup: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	h, err := a.store.ProjectHook(ctx, "shadows")
	if err != nil {
		t.Fatal(err)
	}
	gh := func(full, tag string) (int, string) {
		body, _ := json.Marshal(map[string]any{"action": "published", "release": map[string]any{"tag_name": tag, "html_url": "https://github.com/" + full + "/releases/" + tag},
			"repository": map[string]any{"full_name": full}})
		mac := hmac.New(sha256.New, []byte(h.Secret))
		mac.Write(body)
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/hooks/github/shadows", bytes.NewReader(body))
		req.Header.Set("X-GitHub-Event", "release")
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		resp, out := anon.do(req)
		return resp.StatusCode, out
	}
	if code, out := gh("someone/else", "v1.1.0"); code != http.StatusConflict {
		t.Errorf("a release from another repository: %d %s", code, out)
	}
	if code, out := gh("maker/shadows", "v1.1.0"); code != http.StatusAccepted || !strings.Contains(out, `"building":"v1.1.0"`) {
		t.Fatalf("release webhook: %d %s", code, out)
	}
	a.srvr.Wait()
	if in := inputs(); len(in) != 2 || in[1]["version"] != "1.1.0" {
		t.Errorf("the webhook's build: %v", in)
	}
}

// A DRED without runners: a native mod listed by "dred import", its tags built by hand.
func TestBuildByHand(t *testing.T) {
	ctx := context.Background()
	ff := &buildForge{fakeForge: &fakeForge{private: map[string]bool{}}, onMain: true, missing: map[string]bool{}}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	a := newApp(t, func(c *config.Config) {
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects", MirrorHosts: []string{"github.com"}}
	})
	defer func(d time.Duration) { mirrorWait = d }(mirrorWait)
	mirrorWait = 50 * time.Millisecond
	staff := a.browser()
	staff.signInStaff()
	owner, err := a.store.UserByIdentity(ctx, "stub", "staff-1")
	if err != nil {
		t.Fatal(err)
	}
	noFiles := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	good := func() Listing {
		return Listing{ID: "shadows", Name: "Shadows", Author: "Maker", License: "MIT", Native: &ListedNative{Source: "https://github.com/Maker/shadows",
			Recipe: "meson-mingw64", ClientBuild: 16042, Files: []string{"build/version.dll -> version.dll", "LICENSE -> shadows/LICENSE.txt"}}}
	}
	for name, change := range map[string]func(*Listing){
		"host":    func(l *Listing) { l.Native.Source = "https://example.org/a/b" },
		"recipe":  func(l *Listing) { l.Native.Recipe = "make" },
		"client":  func(l *Listing) { l.Native.ClientBuild = 0 },
		"files":   func(l *Listing) { l.Native.Files = []string{"../x -> version.dll"} },
		"zip":     func(l *Listing) { l.Zip = "x.zip" },
		"licence": func(l *Listing) { l.License = "" },
	} {
		l := good()
		change(&l)
		if _, err := a.srvr.ImportListing(ctx, owner, l, noFiles, true); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
	const all = "project; a mirror of https://github.com/Maker/shadows; build settings"
	for i, want := range []string{"would add " + all, "added " + all, "nothing to do: it is there"} {
		if got, err := a.srvr.ImportListing(ctx, owner, good(), noFiles, i == 0); err != nil || got != want {
			t.Fatalf("import %d: %q %v", i, got, err)
		}
	}
	if p, _ := a.store.Project(ctx, "shadows"); p.Discovery || p.Repo != "https://github.com/Maker/shadows" || p.Kind != catalog.KindNative {
		t.Fatalf("the listing: %+v", p)
	}

	// The site starts nothing itself, and says so.
	if _, body := staff.get("/p/shadows/edit"); !strings.Contains(body, `id="by-hand"`) || strings.Contains(body, `id="build-tag"`) {
		t.Errorf("the edit page offers a build nothing would run")
	}
	if resp, _ := staff.post("/p/shadows/native/build", url.Values{"tag": {"v1.0.0"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("build tag: %d", resp.StatusCode)
	}

	if _, err := a.srvr.BuildByHand(ctx, catalog.User{ID: owner.ID + 99}, "shadows", "v1.0.0"); err == nil {
		t.Error("another account's build was recorded")
	}
	first, err := a.srvr.BuildByHand(ctx, owner, "shadows", "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	in, err := a.srvr.BuildByHand(ctx, owner, "shadows", "v1.0.0") // the first run died
	if err != nil || in["build"] != first["build"] || in["token"] == first["token"] {
		t.Fatalf("again: %v %v", in, err)
	}
	if in["recipe"] != "meson-mingw64" || in["version"] != "1.0.0" || in["files"] != "build/version.dll LICENSE" || in["dred"] == "" {
		t.Errorf("the run's parameters: %v", in)
	}
	source := func(tok string) int {
		req, _ := http.NewRequest(http.MethodGet, a.srv.URL+"/forge/builds/"+in["build"]+"/source", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, _ := a.browser().do(req)
		return resp.StatusCode
	}
	if code := source(first["token"]); code != http.StatusUnauthorized {
		t.Errorf("the first run's token: %d", code)
	}
	if code := source(in["token"]); code != http.StatusOK {
		t.Errorf("the source: %d", code)
	}
	if len(ff.inputs) != 0 {
		t.Errorf("the forge was asked to run something: %v", ff.inputs)
	}
	// A manual retry must go through the same OIDC path as automatic dispatch.
	const run = "52169799579"
	a.srvr.cfg.Forge.Actions = &config.Actions{}
	a.srvr.cfg.Forge.NativeCommand = []string{"sh", "-ec", `read -r data || :; test "$data" = '{"build":"` + in["build"] + `","files":"build/version.dll LICENSE","recipe":"meson-mingw64","version":"1.0.0"}'; echo ` + run}
	a.srvr.actions = fakeActions(run)
	retry, err := a.srvr.BuildByHand(ctx, owner, "shadows", "v1.0.0")
	if err != nil || retry["token"] != "" || retry["state"] != "dispatched" {
		t.Fatalf("dispatch: %v %v", err, retry)
	}
	exchange := func(id, token, header string, want int) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/forge/builds/"+id+"/actions", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-DRED-Run", header)
		resp, body := a.browser().do(req)
		if resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("exchange: %d want %d", resp.StatusCode, want)
		}
		return body
	}
	if source(run) != 401 || source(actionsRun(run)) != 401 || source(in["token"]) != 401 {
		t.Fatal("public identifier or old token authorized")
	}
	exchange("0", run, run, 204)
	exchange(in["build"], "invalid", run, 401)
	exchange(in["build"], "other", run, 401)
	exchange(in["build"], "other", "other", 403)
	exchange("999", run, run, 403)
	credential := exchange(in["build"], run, run, 200)
	exchange(in["build"], run, run, 403)
	if source(credential) != 200 {
		t.Error("exchanged credential refused")
	}
	a.srvr.cfg.Forge.NativeCommand = []string{"echo", "invalid"}
	if _, err := a.srvr.BuildByHand(ctx, owner, "shadows", "v1.0.0"); err == nil {
		t.Fatal("dispatcher without a run ID succeeded")
	}
	if source(credential) != 401 {
		t.Error("old credential survived retry")
	}
}

type fakeActions string

func (a fakeActions) Verify(_ context.Context, raw string) (string, error) {
	if raw == string(a) || raw == "other" {
		return raw, nil
	}
	return "", errors.New("bad test token")
}

// --- Fingerprints for the app (spec 6.1) ------------------------------------------

func TestFingerprints(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, nil)
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")
	// A release stored before fingerprints were kept: the backfill reads its file.
	sum, size, err := a.srvr.blobs.Put(bytes.NewReader(fieldKitZip(t, "1.1.14", "release")), ".zip")
	if err != nil {
		t.Fatal(err)
	}
	v114, _ := catalog.ParseVersion("1.1.14")
	if _, err := a.store.CreateRelease(ctx, catalog.Release{ProjectID: "bezgelor-field-kit", Version: v114, Channel: catalog.ChannelRelease, FileSHA256: sum, FileSize: size,
		FileName: "k.zip", State: catalog.ReleasePublished, PublishedAt: a.now(), CreatedAt: a.now()}); err != nil {
		t.Fatal(err)
	}
	a.srvr.Backfill(ctx)
	seeded, err := a.store.Release(ctx, "bezgelor-field-kit", v114)
	if err != nil || seeded.FolderSHA256 == "" || len(seeded.Files) == 0 || !strings.HasPrefix(seeded.Files[0].Name, "BezgelorFieldKit/") {
		t.Fatalf("backfilled release: %+v %v", seeded, err)
	}
	// An upload is fingerprinted as it is stored.
	zip := fieldKitZip(t, "1.2.0", "release")
	if resp, body := staff.upload("bezgelor-field-kit", zip, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", resp.StatusCode, body)
	}
	v120, _ := catalog.ParseVersion("1.2.0")
	rel, _ := a.store.Release(ctx, "bezgelor-field-kit", v120)
	_, want, _ := addonzip.Fingerprint(zip)
	if rel.FolderSHA256 != want {
		t.Fatalf("upload fingerprint %q, want %q", rel.FolderSHA256, want)
	}
	post := func(body string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/api/v1/fingerprints", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return anon.do(req)
	}
	resp, body := post(`{"folders": ["` + want + `", "` + strings.Repeat("0", 64) + `"]}`)
	var out struct {
		Matches []struct{ Folder, Project, Version, URL string } `json:"matches"`
	}
	json.Unmarshal([]byte(body), &out)
	if resp.StatusCode != http.StatusOK || len(out.Matches) != 1 || out.Matches[0].Project != "bezgelor-field-kit" || out.Matches[0].Version != "1.2.0" {
		t.Errorf("fingerprint lookup: %d %s", resp.StatusCode, body)
	}
	if _, body := anon.get("/api/v1/projects/bezgelor-field-kit/releases/1.2.0"); !strings.Contains(body, `"folder_sha256": "`+want+`"`) || !strings.Contains(body, `"BezgelorFieldKit/toc.xml"`) {
		t.Errorf("the release API lacks the fingerprint: %s", body)
	}
	// Both backfilled and newly uploaded addons have file lists, just like native mods.
	for _, version := range []string{"1.1.14", "1.2.0"} {
		resp, body := anon.get("/p/bezgelor-field-kit/v/" + version)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Addon files") || !strings.Contains(body, "BezgelorFieldKit/toc.xml") {
			t.Errorf("addon %s: missing release file list (HTTP %d)", version, resp.StatusCode)
		}
		for _, text := range []string{"Native client mod", "Runs native code", "Client build", `id="native-files"`} {
			if strings.Contains(body, text) {
				t.Errorf("addon %s: unexpected %q on release page", version, text)
			}
		}
	}
	for _, bad := range []string{`{"folders": ["XYZ"]}`, `not json`, `{"folders": [` + strings.Repeat(`"`+want+`",`, 500) + `"` + want + `"]}`} {
		if resp, _ := post(bad); resp.StatusCode < 400 {
			t.Errorf("bad request %.40q: %d", bad, resp.StatusCode)
		}
	}
	// A hidden project's releases are not matched.
	if resp, _ := staff.post("/p/bezgelor-field-kit/state", url.Values{"state": {"hidden"}, "reason": {"test"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("hide: %d", resp.StatusCode)
	}
	if _, body := post(`{"folders": ["` + want + `"]}`); !strings.Contains(body, `"matches": []`) {
		t.Errorf("a hidden project matched: %s", body)
	}
}

func TestAppFiles(t *testing.T) {
	data := t.TempDir()
	a := newApp(t, func(c *config.Config) { c.DataDir = data })
	b := a.browser()
	if resp, _ := b.get("/app/latest.json"); resp.StatusCode != http.StatusNoContent {
		t.Errorf("no app published: %d", resp.StatusCode)
	}
	dir := filepath.Join(data, "app")
	if err := os.MkdirAll(filepath.Join(dir, "folder"), 0o750); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{"app/latest.json": `{"version":"1.0.0"}`, "app/DRED_1.0.0.AppImage": "file", "app/.hidden": "no", "secret": "no"} {
		if err := os.WriteFile(filepath.Join(data, p), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(data, "secret"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	resp, body := b.get("/app/latest.json")
	if resp.StatusCode != 200 || body != `{"version":"1.0.0"}` || resp.Header.Get("Content-Type") != "application/json" || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("feed: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	resp, body = b.get("/app/DRED_1.0.0.AppImage")
	if resp.StatusCode != 200 || body != "file" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("file: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	for _, p := range []string{"missing", ".hidden", "folder", "link", "..%2Fsecret", "%2e%2e%2fsecret"} {
		if resp, body := b.get("/app/" + p); resp.StatusCode != http.StatusNotFound || body == "no" {
			t.Errorf("%s: %d %q", p, resp.StatusCode, body)
		}
	}
}

// The Install button shows once DRED offers the app and the addon has a release to install.
func TestInstallButton(t *testing.T) {
	data := t.TempDir()
	a := newApp(t, func(c *config.Config) { c.DataDir = data })
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")
	const page, link = "/p/bezgelor-field-kit", `href="dred://install/bezgelor-field-kit"`
	shown := func(when string, want bool) {
		t.Helper()
		resp, body := anon.get(page)
		if resp.StatusCode != http.StatusOK || strings.Contains(body, link) != want {
			t.Errorf("%s: %d, install link shown %v, want %v", when, resp.StatusCode, !want, want)
		}
	}
	if err := os.MkdirAll(filepath.Join(data, "app"), 0o750); err != nil {
		t.Fatal(err)
	}
	feed := filepath.Join(data, "app", "latest.json")
	if err := os.WriteFile(feed, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shown("no release", false)
	if resp, body := staff.upload("bezgelor-field-kit", fieldKitZip(t, "1.2.0", "release"), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", resp.StatusCode, body)
	}
	shown("app and release", true)
	if err := os.Remove(feed); err != nil {
		t.Fatal(err)
	}
	shown("no app", false)
	if err := os.WriteFile(filepath.Join(data, "app", "DRED_0.1.0_x64-setup.exe"), []byte("app"), 0o600); err != nil {
		t.Fatal(err)
	}
	shown("an installer and no feed", true)
}

func TestShortAddress(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/maker/shadows/issues": "maker/shadows/issues",
		"https://codeberg.org/maker/shadows/":     "codeberg.org/maker/shadows",
		"http://example.org/x":                    "example.org/x",
	} {
		if got := shortAddress(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestGitHubSignIn(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") == "" || q.Get("client_id") != "dred" || q.Get("scope") != "" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || !strings.HasSuffix(q.Get("redirect_uri"), "/auth/github/callback") {
			t.Error("unexpected GitHub authorization parameters")
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=good&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if r.PostFormValue("client_secret") != "secret" || r.PostFormValue("code") != "good" || r.PostFormValue("code_verifier") == "" {
			t.Error("bad GitHub token request")
		}
		io.WriteString(w, `{"access_token":"test-token"}`)
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing GitHub authorization")
		}
		io.WriteString(w, `{"id":12345,"login":"someone","name":"Kaihanga","email":"same@example.org"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	appWithGitHub := func() *app {
		return newApp(t, func(c *config.Config) {
			c.OpenUploads = true
			c.Providers = append(c.Providers, config.Provider{Name: "github", Label: "GitHub", Type: "github", ClientID: "dred", ClientSecret: "secret",
				AuthURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token", UserURL: srv.URL + "/user"})
		})
	}
	for _, link := range []bool{false, true} {
		a := appWithGitHub()
		owner, b := a.browser(), a.browser()
		owner.signInStaff()
		if _, body := b.get("/signin"); !strings.Contains(body, "Sign in with GitHub") {
			t.Fatal("no GitHub option")
		}
		if _, body := b.follow("/auth/github/login"); !strings.Contains(body, `id="name-form"`) {
			t.Fatal("expected name chooser")
		}
		if v := b.viewer(); v == nil || v.User.Email != "" || v.Admin || v.User.DisplayName != "" {
			t.Fatal("imported public profile or joined account")
		}
		if link {
			if resp, _ := owner.follow("/auth/github/login?link=1"); resp.StatusCode != 200 || b.viewer() != nil {
				t.Fatal("explicit link failed")
			}
			if _, body := a.browser().follow("/auth/github/login"); !strings.Contains(body, `id="two-step"`) {
				t.Fatal("linked sign-in skipped two-step check")
			}
			continue
		}
		if resp, _ := b.post("/account/name", url.Values{"name": {"Kaihanga"}}); resp.StatusCode != 422 {
			t.Fatal("allowed duplicate name")
		}
		b.post("/account/name", url.Values{"name": {"New Author"}})
		if resp, _ := b.get("/projects/new"); !strings.HasPrefix(resp.Header.Get("Location"), "/account/2fa") {
			t.Fatal("publishing must require two-step verification")
		}
		b.enrol("12345")
		if resp, _ := b.get("/projects/new"); resp.StatusCode != 200 {
			t.Fatal("GitHub author cannot publish")
		}
		if resp, _ := owner.follow("/auth/github/login?link=1"); resp.StatusCode != 409 {
			t.Fatal("linked completed accounts")
		}
	}
}

func TestRepositoryFooter(t *testing.T) {
	b := newApp(t, nil).browser()
	for _, path := range []string{"/", "/projects", "/signin", "/get"} {
		resp, body := b.get(path)
		_, tail, _ := strings.Cut(body, "<footer>")
		footer, _, _ := strings.Cut(tail, "</footer>")
		if resp.StatusCode != http.StatusOK || !strings.Contains(footer, `href="https://github.com/Bezgelor/dred"`) ||
			!strings.Contains(footer, `alt="DRED on GitHub"`) || !strings.Contains(footer, `src="/static/github.svg`) {
			t.Errorf("missing GitHub repository link in %s footer", path)
		}
	}
	resp, _ := b.get("/static/github.svg")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Errorf("GitHub mark: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestConnectGit(t *testing.T) {
	ff := &fakeForge{private: map[string]bool{}}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.DataDir = t.TempDir()
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects", ClientSecret: strings.Repeat("k", 40), SourceName: "DRED", SourceID: 7}
	})
	owner, staff, anon := a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	owner.signIn("stub", a.stub, "player-7")
	owner.enrol("player-7")
	for _, tc := range []struct{ id, host string }{{"mine", "forge"}, {"outside", ""}} {
		if resp, body := owner.post("/projects", url.Values{"id": {tc.id}, "name": {"Name " + tc.id}, "kind": {"addon"}, "license": {"MIT"}, "host": {tc.host}}); resp.StatusCode != 303 {
			t.Fatalf("create %s: %d %s", tc.id, resp.StatusCode, body)
		}
	}
	for _, tc := range []struct {
		who  *browser
		id   string
		want bool
	}{{owner, "mine", true}, {staff, "mine", false}, {anon, "mine", false}, {owner, "outside", false}} {
		path := "/p/" + tc.id
		_, body := tc.who.get(path)
		if strings.Contains(body, `href="`+path+`/git"`) != tc.want {
			t.Errorf("Connect Git link for %s, want %t", path, tc.want)
		}
		resp, body := tc.who.get(path + "/git")
		if (resp.StatusCode == 200) != tc.want {
			t.Errorf("setup for %s: %d, want visible %t", path, resp.StatusCode, tc.want)
		}
		if tc.want {
			for _, part := range []string{"Connect Git", "/account/handle?return=", "git clone " + fs.URL + "/projects/mine.git", "Windows", "Linux", "macOS", "oauthClientId", "/login/oauth/authorize", "/login/oauth/access_token", "/user/settings/applications", "/user/settings/keys", "/static/connect-git.js"} {
				if !strings.Contains(body, part) {
					t.Errorf("missing %q", part)
				}
			}
			if strings.Contains(body, "forge-admin") || strings.Contains(body, strings.Repeat("k", 40)) {
				t.Error("setup exposes a secret")
			}
		}
	}
}

func TestConnectGitEligibility(t *testing.T) {
	owner := &viewer{User: catalog.User{ID: 1}}
	const origin = "https://git.example.org"
	for _, tc := range []struct {
		name, origin, repo string
		state              catalog.ProjectState
		mirror, want       bool
	}{
		{"listed", origin, "projects/mod", catalog.StateListed, false, true},
		{"draft", origin + ":8443", "projects/mod", catalog.StateDraft, false, true},
		{"hidden", origin, "projects/mod", catalog.StateHidden, false, false},
		{"archived", origin, "projects/mod", catalog.StateArchived, false, false},
		{"mirror", origin, "projects/mod", catalog.StateListed, true, false},
		{"insecure", "http://git.example.org", "projects/mod", catalog.StateListed, false, false},
		{"bad host", origin + ";echo", "projects/mod", catalog.StateListed, false, false},
		{"bad repo", origin, "projects/mod;echo", catalog.StateListed, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Server{idp: &idProvider{}}
			s.cfg.Forge = config.Forge{URL: tc.origin, Org: "projects"}
			p := catalog.Project{ID: "mod", Kind: catalog.KindNative, ForgeRepo: tc.repo, State: tc.state, Owners: []catalog.User{owner.User}}
			if tc.mirror {
				p.Repo = "https://github.com/example/mod"
			}
			if got := s.canConnectGit(owner, p); got != tc.want {
				t.Errorf("canConnectGit = %t, want %t", got, tc.want)
			}
		})
	}
}
