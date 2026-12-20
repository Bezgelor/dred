// Package oidcstub is a small OpenID Connect provider for tests and local
// trials: discovery, JWKS, an authorisation endpoint with a user picker, and a
// token endpoint that checks PKCE. It is not for production.
package oidcstub

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// User is someone the stub can sign in.
type User struct {
	Subject       string
	Name          string
	Email         string
	EmailVerified bool
}

// Claims are the ID token's claims; Mutate may change them before signing.
type Claims struct {
	jwt.Claims
	Nonce         string `json:"nonce,omitempty"`
	Name          string `json:"name,omitempty"`
	Email         string `json:"email,omitempty"`
	EmailVerified any    `json:"email_verified,omitempty"` // nil leaves it out; false stays
	AZP           string `json:"azp,omitempty"`
}

type grant struct {
	user        User
	clientID    string
	redirectURI string
	nonce       string
	challenge   string
	expires     time.Time
}

// Provider is the stub. Set the exported fields before serving.
type Provider struct {
	Issuer       string // must equal the URL it is served at
	ClientID     string
	ClientSecret string
	Users        []User
	// AutoLogin, if set, signs this subject in without showing the picker.
	AutoLogin string
	// Mutate, if set, changes the claims before signing (tests of bad tokens).
	Mutate func(*Claims)
	// SignWith, if set, signs with this key instead of the published one.
	SignWith *rsa.PrivateKey
	// Now overrides the clock.
	Now func() time.Time

	once  sync.Once
	mu    sync.Mutex
	key   *rsa.PrivateKey
	kid   string
	codes map[string]grant
}

func newKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

// firstKey is shared by every stub of a process: RSA keys are slow to make.
var firstKey = sync.OnceValue(newKey)

// Rotate replaces the signing key with a new one under another id.
func (p *Provider) Rotate() {
	p.init()
	k := newKey()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.key, p.kid = k, random()
}

func (p *Provider) signing() (*rsa.PrivateKey, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.key, p.kid
}

func (p *Provider) init() {
	p.once.Do(func() {
		p.key, p.kid = firstKey(), "stub-1"
		p.codes = map[string]grant{}
		if p.Now == nil {
			p.Now = time.Now
		}
	})
}

// ServeHTTP routes the stub's endpoints.
func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.init()
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		writeJSON(w, map[string]any{
			"issuer":                                p.Issuer,
			"authorization_endpoint":                p.Issuer + "/authorize",
			"token_endpoint":                        p.Issuer + "/token",
			"jwks_uri":                              p.Issuer + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic"},
			"scopes_supported":                      []string{"openid", "profile", "email"},
		})
	case "/jwks":
		key, kid := p.signing()
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: kid, Algorithm: "RS256", Use: "sig"}}})
	case "/authorize":
		p.authorize(w, r)
	case "/token":
		p.token(w, r)
	default:
		http.NotFound(w, r)
	}
}

var picker = template.Must(template.New("p").Parse(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>OIDC stub</title></head>
<body style="font-family:sans-serif;background:#17191b;color:#e4e1d8;padding:2em">
<h1>OIDC stub: sign in as</h1><form method="post">{{range .Hidden}}<input type="hidden" name="{{.K}}" value="{{.V}}">{{end}}
{{range .Users}}<p><button name="subject" value="{{.Subject}}">{{.Name}} ({{.Subject}})</button></p>{{end}}</form></body></html>`))

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.Form
	if q.Get("response_type") != "code" || q.Get("client_id") != p.ClientID || q.Get("redirect_uri") == "" {
		http.Error(w, "bad authorisation request", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "PKCE S256 required", http.StatusBadRequest)
		return
	}
	if q.Get("state") == "" || q.Get("nonce") == "" {
		http.Error(w, "state and nonce required", http.StatusBadRequest)
		return
	}
	subject := p.AutoLogin
	if r.Method == http.MethodPost {
		subject = q.Get("subject")
	}
	if subject == "" {
		type kv struct{ K, V string }
		var hidden []kv
		for _, k := range []string{"response_type", "client_id", "redirect_uri", "scope", "state", "nonce", "code_challenge", "code_challenge_method"} {
			hidden = append(hidden, kv{k, q.Get(k)})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		picker.Execute(w, map[string]any{"Hidden": hidden, "Users": p.Users})
		return
	}
	var user *User
	for i := range p.Users {
		if p.Users[i].Subject == subject {
			user = &p.Users[i]
		}
	}
	if user == nil {
		http.Error(w, "unknown user", http.StatusBadRequest)
		return
	}
	code := random()
	p.mu.Lock()
	p.codes[code] = grant{user: *user, clientID: q.Get("client_id"), redirectURI: q.Get("redirect_uri"), nonce: q.Get("nonce"),
		challenge: q.Get("code_challenge"), expires: p.Now().Add(time.Minute)}
	p.mu.Unlock()
	u, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	rq := u.Query()
	rq.Set("code", code)
	rq.Set("state", q.Get("state"))
	u.RawQuery = rq.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil {
		tokenError(w, "invalid_request")
		return
	}
	// HTTP Basic only, each half form-encoded (RFC 6749, 2.3.1).
	id, secret, ok := r.BasicAuth()
	id, err1 := url.QueryUnescape(id)
	secret, err2 := url.QueryUnescape(secret)
	if !ok || err1 != nil || err2 != nil || r.PostForm.Has("client_secret") || id != p.ClientID || subtle.ConstantTimeCompare([]byte(secret), []byte(p.ClientSecret)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		tokenError(w, "invalid_client")
		return
	}
	p.mu.Lock()
	g, found := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code")) // one use
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	switch {
	case r.PostForm.Get("grant_type") != "authorization_code", !found, p.Now().After(g.expires),
		g.clientID != id, g.redirectURI != r.PostForm.Get("redirect_uri"),
		base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge:
		w.WriteHeader(http.StatusBadRequest)
		tokenError(w, "invalid_grant")
		return
	}
	now := p.Now()
	c := Claims{
		Claims: jwt.Claims{Issuer: p.Issuer, Subject: g.user.Subject, Audience: jwt.Audience{p.ClientID},
			IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), Expiry: jwt.NewNumericDate(now.Add(5 * time.Minute))},
		Nonce: g.nonce, Name: g.user.Name, Email: g.user.Email, EmailVerified: g.user.EmailVerified,
	}
	if p.Mutate != nil {
		p.Mutate(&c)
	}
	key, kid := p.signing()
	if p.SignWith != nil {
		key = p.SignWith
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: kid}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idToken, err := jwt.Signed(signer).Claims(c).Serialize()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"access_token": random(), "token_type": "Bearer", "expires_in": 300, "id_token": idToken})
}

func tokenError(w http.ResponseWriter, code string) {
	writeJSON(w, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func random() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
