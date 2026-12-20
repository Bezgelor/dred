// Package auth is DRED's sign-in: the OpenID Connect client (authorisation
// code with PKCE), GitHub's OAuth 2 sign-in, local passwords, and the random
// tokens and hashes sessions use.
package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"dred/internal/config"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// Claims is what DRED keeps from a provider: an opaque subject, a display
// name and an email (recorded, never used to join accounts).
type Claims struct {
	Subject       string
	Name          string
	Email         string
	EmailVerified bool
}

// Provider is a sign-in provider.
type Provider interface {
	Name() string
	Label() string
	// AuthURL is where the browser goes to sign in.
	AuthURL(ctx context.Context, state, nonce, challenge, redirectURI string) (string, error)
	// Exchange trades the code for the signed-in subject, checking everything.
	Exchange(ctx context.Context, code, verifier, nonce, redirectURI string) (Claims, error)
}

// RandomToken returns n random bytes, base64url encoded.
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashToken is the stored form of a bearer token (sessions).
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// NewVerifier returns a PKCE code verifier (RFC 7636: 43 characters).
func NewVerifier() string { return RandomToken(32) }

// Challenge is the S256 code challenge of a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// --- Passwords --------------------------------------------------------------

const (
	passwordScheme     = "pbkdf2-sha256"
	passwordIterations = 600_000 // OWASP 2023 guidance for PBKDF2-HMAC-SHA256
	minPasswordLength  = 12
)

// HashPassword hashes a password for a local account.
func HashPassword(pw string) (string, error) {
	if len([]rune(pw)) < minPasswordLength {
		return "", fmt.Errorf("password: at least %d characters", minPasswordLength)
	}
	return hashPassword(pw, passwordIterations)
}

func hashPassword(pw string, iter int) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", passwordScheme, iter, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// CheckPassword reports whether pw matches hash, in constant time.
func CheckPassword(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != passwordScheme {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 || iter > 10_000_000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// DummyCheck spends the time of a password check, so a missing account and a
// wrong password take as long.
func DummyCheck(pw string) {
	CheckPassword("pbkdf2-sha256$600000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", pw)
}

// --- OpenID Connect -----------------------------------------------------------

// OIDC is an OpenID Connect provider (a Bezgelor portal, or any other).
type OIDC struct {
	cfg    config.Provider
	client *http.Client

	mu        sync.Mutex
	discovery *discovery
	keys      jose.JSONWebKeySet
}

type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// RS256 only: every OpenID provider must offer it, and it is what a provider
// uses for a client that registered nothing else.
var signingAlgs = []jose.SignatureAlgorithm{jose.RS256}

// ErrEmailUnconfirmed refuses a sign-in whose ID token does not say
// "email_verified": true.
var ErrEmailUnconfirmed = errors.New("the provider has not confirmed this account's email address")

// NewOIDC makes a provider; discovery happens on first use. client may be nil.
func NewOIDC(cfg config.Provider, client *http.Client) *OIDC {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &OIDC{cfg: cfg, client: client}
}

func (p *OIDC) Name() string  { return p.cfg.Name }
func (p *OIDC) Label() string { return p.cfg.Label }

func getJSON(ctx context.Context, c *http.Client, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", u, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
}

func (p *OIDC) discover(ctx context.Context) (*discovery, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.discovery != nil {
		return p.discovery, nil
	}
	var d discovery
	if err := getJSON(ctx, p.client, strings.TrimSuffix(p.cfg.Issuer, "/")+"/.well-known/openid-configuration", &d); err != nil {
		return nil, fmt.Errorf("oidc %s: discovery: %w", p.cfg.Name, err)
	}
	if d.Issuer != p.cfg.Issuer {
		return nil, fmt.Errorf("oidc %s: discovery issuer %q does not match the configured issuer %q", p.cfg.Name, d.Issuer, p.cfg.Issuer)
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return nil, fmt.Errorf("oidc %s: discovery document is missing endpoints", p.cfg.Name)
	}
	p.discovery = &d
	return &d, nil
}

func (p *OIDC) AuthURL(ctx context.Context, state, nonce, challenge, redirectURI string) (string, error) {
	d, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	scopes := p.cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {p.cfg.ClientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {strings.Join(scopes, " ")},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return addQuery(d.AuthorizationEndpoint, q)
}

func addQuery(base string, q url.Values) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	all := u.Query()
	for k, v := range q {
		all[k] = v
	}
	u.RawQuery = all.Encode()
	return u.String(), nil
}

// postForm posts a token request and decodes the JSON answer.
func postForm(ctx context.Context, c *http.Client, endpoint, clientID, secret string, basic bool, form url.Values, v any) error {
	if !basic && secret != "" {
		form.Set("client_secret", secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if basic && secret != "" {
		req.SetBasicAuth(url.QueryEscape(clientID), url.QueryEscape(secret))
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return fmt.Errorf("token endpoint: %s", e.Error)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("token endpoint: status %d", resp.StatusCode)
	}
	return json.Unmarshal(body, v)
}

type idClaims struct {
	Nonce             string `json:"nonce"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
	Email             string `json:"email"`
	EmailVerified     any    `json:"email_verified"` // only a real true counts, not "true" or 1
	AZP               string `json:"azp"`
}

func (p *OIDC) Exchange(ctx context.Context, code, verifier, nonce, redirectURI string) (Claims, error) {
	d, err := p.discover(ctx)
	if err != nil {
		return Claims{}, err
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI},
		"client_id": {p.cfg.ClientID}, "code_verifier": {verifier}}
	if err := postForm(ctx, p.client, d.TokenEndpoint, p.cfg.ClientID, p.cfg.ClientSecret, true, form, &tok); err != nil {
		return Claims{}, fmt.Errorf("oidc %s: %w", p.cfg.Name, err)
	}
	if tok.IDToken == "" {
		return Claims{}, fmt.Errorf("oidc %s: no id_token in the token response", p.cfg.Name)
	}
	return p.verify(ctx, d, tok.IDToken, nonce)
}

func (p *OIDC) verify(ctx context.Context, d *discovery, raw, nonce string) (Claims, error) {
	t, err := jwt.ParseSigned(raw, signingAlgs)
	if err != nil {
		return Claims{}, fmt.Errorf("oidc %s: id_token: %w", p.cfg.Name, err)
	}
	if len(t.Headers) != 1 {
		return Claims{}, fmt.Errorf("oidc %s: id_token: want one signature", p.cfg.Name)
	}
	key, err := p.key(ctx, d, t.Headers[0].KeyID)
	if err != nil {
		return Claims{}, err
	}
	var std jwt.Claims
	var c idClaims
	if err := t.Claims(key, &std, &c); err != nil {
		return Claims{}, fmt.Errorf("oidc %s: id_token signature: %w", p.cfg.Name, err)
	}
	if err := std.ValidateWithLeeway(jwt.Expected{Issuer: p.cfg.Issuer, AnyAudience: jwt.Audience{p.cfg.ClientID}, Time: time.Now()}, time.Minute); err != nil {
		return Claims{}, fmt.Errorf("oidc %s: id_token: %w", p.cfg.Name, err)
	}
	if std.Expiry == nil {
		return Claims{}, fmt.Errorf("oidc %s: id_token has no expiry", p.cfg.Name)
	}
	if len(std.Audience) > 1 && c.AZP != p.cfg.ClientID {
		return Claims{}, fmt.Errorf("oidc %s: id_token azp %q is not this client", p.cfg.Name, c.AZP)
	}
	if subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1 || nonce == "" {
		return Claims{}, fmt.Errorf("oidc %s: id_token nonce does not match", p.cfg.Name)
	}
	if std.Subject == "" || len(std.Subject) > 255 {
		return Claims{}, fmt.Errorf("oidc %s: id_token subject is empty or too long", p.cfg.Name)
	}
	if c.EmailVerified != true {
		return Claims{}, fmt.Errorf("oidc %s: %w", p.cfg.Name, ErrEmailUnconfirmed)
	}
	name := c.Name
	if name == "" {
		name = c.PreferredUsername
	}
	return Claims{Subject: std.Subject, Name: name, Email: c.Email, EmailVerified: true}, nil
}

// key finds the signing key by id, fetching the key set again once if the id
// is unknown (the provider rotated its keys).
func (p *OIDC) key(ctx context.Context, d *discovery, kid string) (any, error) {
	find := func() []jose.JSONWebKey {
		p.mu.Lock()
		defer p.mu.Unlock()
		if kid == "" {
			return p.keys.Keys
		}
		return p.keys.Key(kid)
	}
	ks := find()
	if len(ks) == 0 {
		var set jose.JSONWebKeySet
		if err := getJSON(ctx, p.client, d.JWKSURI, &set); err != nil {
			return nil, fmt.Errorf("oidc %s: jwks: %w", p.cfg.Name, err)
		}
		p.mu.Lock()
		p.keys = set
		p.mu.Unlock()
		ks = find()
	}
	if len(ks) != 1 {
		return nil, fmt.Errorf("oidc %s: id_token signature: no single key for kid %q", p.cfg.Name, kid)
	}
	if !ks[0].IsPublic() {
		return nil, errors.New("oidc: jwks holds a private key")
	}
	return ks[0].Key, nil
}

// --- GitHub ---------------------------------------------------------------------

// GitHub signs in with GitHub's OAuth 2 (GitHub is not an OIDC provider for
// users). The subject is GitHub's numeric user id, which never changes; the
// login name can.
type GitHub struct {
	cfg    config.Provider
	client *http.Client
}

// NewGitHub makes the provider. client may be nil.
func NewGitHub(cfg config.Provider, client *http.Client) *GitHub {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &GitHub{cfg: cfg, client: client}
}

func (g *GitHub) Name() string  { return g.cfg.Name }
func (g *GitHub) Label() string { return g.cfg.Label }

func (g *GitHub) AuthURL(_ context.Context, state, _, challenge, redirectURI string) (string, error) {
	return addQuery(g.cfg.AuthURL, url.Values{
		"client_id":             {g.cfg.ClientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {"read:user"},
		"state":                 {state},
		"allow_signup":          {"false"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	})
}

func (g *GitHub) Exchange(ctx context.Context, code, verifier, _, redirectURI string) (Claims, error) {
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	form := url.Values{"client_id": {g.cfg.ClientID}, "code": {code}, "redirect_uri": {redirectURI}, "code_verifier": {verifier}}
	if err := postForm(ctx, g.client, g.cfg.TokenURL, g.cfg.ClientID, g.cfg.ClientSecret, false, form, &tok); err != nil {
		return Claims{}, fmt.Errorf("github: %w", err)
	}
	if tok.AccessToken == "" {
		return Claims{}, errors.New("github: no access token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.cfg.UserURL, nil)
	if err != nil {
		return Claims{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := g.client.Do(req)
	if err != nil {
		return Claims{}, fmt.Errorf("github: user: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Claims{}, fmt.Errorf("github: user: status %d", resp.StatusCode)
	}
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); err != nil {
		return Claims{}, fmt.Errorf("github: user: %w", err)
	}
	if u.ID == 0 {
		return Claims{}, errors.New("github: user has no id")
	}
	name := u.Name
	if name == "" {
		name = u.Login
	}
	// GitHub's public email is not a verified claim; record it as unverified.
	return Claims{Subject: strconv.FormatInt(u.ID, 10), Name: name, Email: u.Email}, nil
}

// New builds the configured providers.
func New(ps []config.Provider) []Provider {
	var out []Provider
	for _, p := range ps {
		switch p.Type {
		case "oidc":
			out = append(out, NewOIDC(p, nil))
		case "github":
			out = append(out, NewGitHub(p, nil))
		}
	}
	return out
}
