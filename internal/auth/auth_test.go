package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"dred/internal/config"
	"dred/internal/oidcstub"

	"github.com/go-jose/go-jose/v4/jwt"
)

func TestPKCEChallenge(t *testing.T) {
	// RFC 7636, appendix B.
	got := Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
	if got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge %s", got)
	}
	if v := NewVerifier(); len(v) < 43 || len(v) > 128 {
		t.Fatalf("verifier length %d outside RFC 7636 bounds", len(v))
	}
}

func TestPasswords(t *testing.T) {
	h, err := hashPassword("correct horse", 1000)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, hash, pw string
		want           bool
	}{
		{"right", h, "correct horse", true},
		{"wrong", h, "correct horse.", false},
		{"empty", h, "", false},
		{"garbage hash", "nonsense", "correct horse", false},
		{"wrong scheme", strings.Replace(h, "pbkdf2-sha256", "md5", 1), "correct horse", false},
		{"zero iterations", "pbkdf2-sha256$0$AAAA$AAAA", "x", false},
	}
	for _, tt := range tests {
		if got := CheckPassword(tt.hash, tt.pw); got != tt.want {
			t.Errorf("%s: CheckPassword = %v, want %v", tt.name, got, tt.want)
		}
	}
	h2, _ := hashPassword("correct horse", 1000)
	if h == h2 {
		t.Error("two hashes of one password are equal: salt missing")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Error("a 5-character password was accepted")
	}
}

type stubEnv struct {
	stub     *oidcstub.Provider
	server   *httptest.Server
	provider *OIDC
}

func newStub(t *testing.T) *stubEnv {
	t.Helper()
	stub := &oidcstub.Provider{ClientID: "dred", ClientSecret: "s3cret", AutoLogin: "42",
		Users: []oidcstub.User{{Subject: "42", Name: "Kaihanga", Email: "k@example.org", EmailVerified: true}}}
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)
	stub.Issuer = srv.URL
	p := NewOIDC(config.Provider{Name: "stub", Label: "Stub", Type: "oidc", Issuer: srv.URL, ClientID: "dred", ClientSecret: "s3cret"}, srv.Client())
	return &stubEnv{stub: stub, server: srv, provider: p}
}

// login runs the browser leg: follow the authorisation URL to the redirect
// and return the code and state it carries.
func login(t *testing.T, authURL string) (code, state string) {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorise: status %d", resp.StatusCode)
	}
	u, _ := url.Parse(resp.Header.Get("Location"))
	return u.Query().Get("code"), u.Query().Get("state")
}

func TestOIDCExchange(t *testing.T) {
	const redirect = "http://dred.test/auth/stub/callback"
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tests := []struct {
		name     string
		mutate   func(*oidcstub.Claims)
		signWith *ecdsa.PrivateKey
		verifier func(real string) string
		nonce    func(real string) string
		secret   string
		wantErr  string
	}{
		{name: "valid"},
		{name: "wrong nonce", nonce: func(string) string { return "other" }, wantErr: "nonce"},
		{name: "wrong audience", mutate: func(c *oidcstub.Claims) { c.Audience = jwt.Audience{"someone-else"} }, wantErr: "audience"},
		{name: "wrong issuer", mutate: func(c *oidcstub.Claims) { c.Issuer = "https://evil.example" }, wantErr: "issuer"},
		{name: "expired", mutate: func(c *oidcstub.Claims) { c.Expiry = jwt.NewNumericDate(time.Now().Add(-time.Hour)) }, wantErr: "expired"},
		{name: "not yet valid", mutate: func(c *oidcstub.Claims) { c.NotBefore = jwt.NewNumericDate(time.Now().Add(time.Hour)) }, wantErr: "not valid yet"},
		{name: "bad signature", signWith: other, wantErr: "signature"},
		{name: "several audiences, wrong azp", mutate: func(c *oidcstub.Claims) { c.Audience = jwt.Audience{"dred", "x"}; c.AZP = "x" }, wantErr: "azp"},
		{name: "several audiences, right azp", mutate: func(c *oidcstub.Claims) { c.Audience = jwt.Audience{"dred", "x"}; c.AZP = "dred" }},
		{name: "empty subject", mutate: func(c *oidcstub.Claims) { c.Subject = "" }, wantErr: "subject"},
		{name: "wrong PKCE verifier", verifier: func(string) string { return NewVerifier() }, wantErr: "invalid_grant"},
		{name: "wrong client secret", secret: "nope", wantErr: "invalid_client"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newStub(t)
			env.stub.Mutate, env.stub.SignWith = tt.mutate, tt.signWith
			if tt.secret != "" {
				env.provider.cfg.ClientSecret = tt.secret
			}
			ctx := context.Background()
			verifier, nonce, state := NewVerifier(), RandomToken(16), RandomToken(16)
			au, err := env.provider.AuthURL(ctx, state, nonce, Challenge(verifier), redirect)
			if err != nil {
				t.Fatal(err)
			}
			code, gotState := login(t, au)
			if gotState != state {
				t.Fatalf("state %q, want %q", gotState, state)
			}
			if tt.verifier != nil {
				verifier = tt.verifier(verifier)
			}
			if tt.nonce != nil {
				nonce = tt.nonce(nonce)
			}
			claims, err := env.provider.Exchange(ctx, code, verifier, nonce, redirect)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if claims.Subject != "42" || claims.Name != "Kaihanga" || claims.Email != "k@example.org" || !claims.EmailVerified {
				t.Fatalf("claims %+v", claims)
			}
		})
	}
}

func TestOIDCDiscoveryIssuerMustMatch(t *testing.T) {
	env := newStub(t)
	env.stub.Issuer = "https://somewhere-else.example"
	_, err := env.provider.AuthURL(context.Background(), "s", "n", "c", "http://x/cb")
	if err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("err = %v, want an issuer mismatch", err)
	}
}

func TestGitHub(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.PostForm.Get("code") != "good" || r.PostForm.Get("client_secret") != "gh-secret" || r.PostForm.Get("code_verifier") == "" {
			json.NewEncoder(w).Encode(map[string]string{"error": "bad_verification_code"})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": "tok", "token_type": "bearer"})
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": 583231, "login": "octocat", "name": "", "email": "o@example.org"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p := NewGitHub(config.Provider{Name: "github", Type: "github", ClientID: "gh", ClientSecret: "gh-secret",
		AuthURL: srv.URL + "/login/oauth/authorize", TokenURL: srv.URL + "/login/oauth/access_token", UserURL: srv.URL + "/user"}, srv.Client())
	au, err := p.AuthURL(context.Background(), "st", "n", "ch", "http://x/cb")
	if err != nil || !strings.Contains(au, "state=st") || !strings.Contains(au, "client_id=gh") || !strings.Contains(au, "code_challenge=ch") {
		t.Fatalf("auth URL %s, %v", au, err)
	}
	tests := []struct {
		code    string
		want    Claims
		wantErr bool
	}{
		{"good", Claims{Subject: "583231", Name: "octocat", Email: "o@example.org", EmailVerified: false}, false},
		{"bad", Claims{}, true},
	}
	for _, tt := range tests {
		got, err := p.Exchange(context.Background(), tt.code, "verifier", "n", "http://x/cb")
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("code %s: %+v, %v", tt.code, got, err)
		}
	}
}
