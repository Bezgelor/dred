package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"dred/internal/auth"
	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/forge"
)

// DRED is the forge's OpenID provider (spec 7): the forge has one sign-in,
// "Sign in with DRED", so an account, its 2-step verification and a ban are
// DRED's everywhere. Its only client is the forge, with a fixed redirect.

const (
	codeTTL  = time.Minute
	tokenTTL = 10 * time.Minute
)

type idGrant struct {
	userID    int64
	nonce     string
	challenge string
	expires   time.Time
}

type idProvider struct {
	key *rsa.PrivateKey
	kid string

	mu     sync.Mutex
	codes  map[string]idGrant // one use each
	tokens map[string]idGrant // access tokens, for userinfo
}

// loadIDKey reads the forge sign-in key, making it on first start. It signs
// only forge sign-ins, never releases (those keys stay with the signer, 3.5).
func loadIDKey(dir string) (*rsa.PrivateKey, error) {
	path := filepath.Join(dir, "forge-signin.pem")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
			f.Close()
			return nil, err
		}
		return key, f.Close()
	}
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s: readable by others (mode %v); chmod 600 it", path, fi.Mode().Perm())
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: not a PEM key", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	key, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: not an RSA key", path)
	}
	return key, nil
}

func newIDProvider(key *rsa.PrivateKey) *idProvider {
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	sum := sha256.Sum256(der)
	return &idProvider{key: key, kid: base64.RawURLEncoding.EncodeToString(sum[:12]), codes: map[string]idGrant{}, tokens: map[string]idGrant{}}
}

func (p *idProvider) put(m map[string]idGrant, g idGrant, now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, v := range m {
		if now.After(v.expires) {
			delete(m, k)
		}
	}
	k := auth.RandomToken(32)
	m[k] = g
	return k
}

// take returns a grant and, for codes, removes it: a code is good once.
func (p *idProvider) take(m map[string]idGrant, k string, once bool, now time.Time) (idGrant, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	g, ok := m[k]
	if once {
		delete(m, k)
	}
	return g, ok && now.Before(g.expires)
}

func (s *Server) forgeSignIn() bool { return s.idp != nil }

func (s *Server) oidcDiscovery(w http.ResponseWriter, r *http.Request) {
	b := s.cfg.BaseURL
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer": b, "authorization_endpoint": b + "/oauth/authorize", "token_endpoint": b + "/oauth/token",
		"userinfo_endpoint": b + "/oauth/userinfo", "jwks_uri": b + "/oauth/jwks",
		"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"}, "scopes_supported": []string{"openid", "profile", "email"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"grant_types_supported":                 []string{"authorization_code"}, "code_challenge_methods_supported": []string{"S256"},
		"claims_supported": []string{"sub", "name", "preferred_username", "nickname", "email", "email_verified"},
	})
}

func (s *Server) oidcJWKS(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &s.idp.key.PublicKey, KeyID: s.idp.kid, Algorithm: "RS256", Use: "sig"}}})
}

// oidcAuthorize signs a DRED account in to the forge. The account needs 2-step
// verification and a handle; its forge account is made here if it has none.
func (s *Server) oidcAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// A wrong client or redirect is never redirected to (it could be anyone's).
	if q.Get("client_id") != config.ForgeClientID || q.Get("redirect_uri") != s.cfg.Forge.RedirectURI() {
		s.errorPage(w, r, http.StatusBadRequest, "Unknown application", "DRED signs in only to its own forge.")
		return
	}
	back := func(params url.Values) {
		params.Set("state", q.Get("state"))
		http.Redirect(w, r, s.cfg.Forge.RedirectURI()+"?"+params.Encode(), http.StatusFound)
	}
	if q.Get("response_type") != "code" {
		back(url.Values{"error": {"unsupported_response_type"}})
		return
	}
	if !strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		back(url.Values{"error": {"invalid_scope"}})
		return
	}
	if m := q.Get("code_challenge_method"); q.Get("code_challenge") != "" && m != "S256" {
		back(url.Values{"error": {"invalid_request"}, "error_description": {"PKCE needs S256"}})
		return
	}
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin?return="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	if v.User.Banned {
		back(url.Values{"error": {"access_denied"}})
		return
	}
	on, err := s.twoStepOn(r.Context(), v.User.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !on {
		s.needTwoStep(w, r)
		return
	}
	if v.User.Handle == "" {
		http.Redirect(w, r, "/account/handle?return="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	if err := s.ensureForgeAccount(r.Context(), v.User); err != nil {
		s.log.Error("forge account", "user", v.User.ID, "err", err)
		s.errorPage(w, r, http.StatusBadGateway, "The forge is not answering", "Your forge account could not be made just now. Try again shortly.")
		return
	}
	code := s.idp.put(s.idp.codes, idGrant{userID: v.User.ID, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), expires: s.now().Add(codeTTL)}, s.now())
	back(url.Values{"code": {code}})
}

// writePrivate answers the token and userinfo endpoints: never cached, never
// readable cross-origin (writeJSON's public API headers would allow both).
func writePrivate(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code string) {
	writePrivate(w, status, map[string]string{"error": code})
}

// oidcToken trades a code for an ID token, for the forge only.
func (s *Server) oidcToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	if id != config.ForgeClientID || subtle.ConstantTimeCompare([]byte(secret), []byte(s.cfg.Forge.ClientSecret)) != 1 {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	if r.PostFormValue("grant_type") != "authorization_code" {
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	now := s.now()
	g, ok := s.idp.take(s.idp.codes, r.PostFormValue("code"), true, now)
	if !ok || r.PostFormValue("redirect_uri") != s.cfg.Forge.RedirectURI() {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if g.challenge != "" && subtle.ConstantTimeCompare([]byte(auth.Challenge(r.PostFormValue("code_verifier"))), []byte(g.challenge)) != 1 {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	u, err := s.store.User(r.Context(), g.userID)
	if err != nil || u.Banned || u.Handle == "" {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	claims := s.userClaims(u)
	claims["iss"], claims["aud"], claims["iat"], claims["exp"] = s.cfg.BaseURL, config.ForgeClientID, now.Unix(), now.Add(tokenTTL).Unix()
	if g.nonce != "" {
		claims["nonce"] = g.nonce
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: s.idp.key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", s.idp.kid))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	idToken, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	access := s.idp.put(s.idp.tokens, idGrant{userID: u.ID, expires: now.Add(tokenTTL)}, now)
	writePrivate(w, http.StatusOK, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(tokenTTL.Seconds()), "id_token": idToken, "scope": "openid profile email"})
}

func (s *Server) oidcUserinfo(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	g, valid := s.idp.take(s.idp.tokens, tok, false, s.now())
	if !ok || !valid {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		oauthError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	u, err := s.store.User(r.Context(), g.userID)
	if err != nil || u.Banned {
		oauthError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	writePrivate(w, http.StatusOK, s.userClaims(u))
}

// userClaims say who the account is on the forge. The forge never gets a real
// address: DRED mails authors itself, and forge pages show none.
func (s *Server) userClaims(u catalog.User) map[string]any {
	return map[string]any{"sub": strconv.FormatInt(u.ID, 10), "name": u.DisplayName, "preferred_username": u.Handle, "nickname": u.Handle,
		"email": s.forgeEmail(u), "email_verified": false}
}

func (s *Server) forgeEmail(u catalog.User) string {
	host := "forge.invalid"
	if fu, err := url.Parse(s.cfg.Forge.URL); err == nil && fu.Hostname() != "" && strings.Contains(fu.Hostname(), ".") {
		host = fu.Hostname()
	}
	return u.Handle + "@users.noreply." + host
}

func (s *Server) forgeAccount(u catalog.User) forge.Account {
	return forge.Account{Handle: u.Handle, Email: s.forgeEmail(u), UserID: u.ID, SourceID: s.cfg.Forge.SourceID}
}

// ensureForgeAccount makes the account's forge account, signed in only through
// DRED, and grants access to hosted repositories. Mirrors stay read-only.
func (s *Server) ensureForgeAccount(ctx context.Context, u catalog.User) error {
	if s.forge == nil || !s.forgeSignIn() || u.Handle == "" {
		return nil
	}
	// A password nobody knows: the account signs in through DRED alone.
	if err := s.forge.EnsureUser(ctx, s.forgeAccount(u), auth.RandomToken(32)); err != nil {
		return err
	}
	ps, _, err := s.store.SearchProjects(ctx, catalog.SearchQuery{OwnerID: u.ID, IncludeHidden: true, IncludeDiscovery: true, Limit: 100})
	if err != nil {
		return err
	}
	for _, p := range ps {
		if mirrored(p) {
			continue
		}
		if _, name, ok := strings.Cut(p.ForgeRepo, "/"); ok {
			if err := s.forge.AddCollaborator(ctx, name, u.Handle); err != nil {
				return err
			}
		}
	}
	return nil
}

// syncCollaborator gives (or takes away) an owner's access to a forge repository.
func (s *Server) syncCollaborator(ctx context.Context, p catalog.Project, u catalog.User, owner bool) {
	_, name, ok := strings.Cut(p.ForgeRepo, "/")
	// Still revoke any legacy grant when a mirror owner is removed.
	if s.forge == nil || !ok || u.Handle == "" || (owner && mirrored(p)) {
		return
	}
	var err error
	if owner {
		err = s.ensureForgeAccount(ctx, u) // adds every repository the account owns, this one too
	} else {
		err = s.forge.RemoveCollaborator(ctx, name, u.Handle)
	}
	if err != nil {
		s.log.Error("forge collaborator", "project", p.ID, "user", u.ID, "owner", owner, "err", err)
	}
}
