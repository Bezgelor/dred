package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"dred/internal/config"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// CircleCI verifies workload identities, independently of DRED user sign-in.
// Trust only the configured organization's issuer and key endpoint.
type CircleCI struct {
	cfg          config.CircleCI
	issuer, jwks string
	client       *http.Client
	mu           sync.Mutex
	keys         jose.JSONWebKeySet
	fetched      time.Time
}

func NewCircleCI(cfg config.CircleCI) *CircleCI {
	issuer := "https://oidc.circleci.com/org/" + cfg.Org
	return &CircleCI{cfg: cfg, issuer: issuer, jwks: issuer + "/.well-known/jwks-pub.json",
		client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *CircleCI) key(ctx context.Context, kid string) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Bound refreshes even when an unauthenticated caller supplies arbitrary key IDs.
	age := time.Since(c.fetched)
	if age >= time.Hour || (age >= time.Minute && len(c.keys.Key(kid)) == 0) {
		c.fetched = time.Now()
		var set jose.JSONWebKeySet
		if err := getJSON(ctx, c.client, c.jwks, &set); err != nil {
			c.keys = jose.JSONWebKeySet{}
			return nil, errors.New("CircleCI signing keys unavailable")
		}
		c.keys = set
	}
	keys := c.keys.Key(kid)
	if len(keys) != 1 || !keys[0].IsPublic() || (keys[0].Use != "" && keys[0].Use != "sig") || (keys[0].Algorithm != "" && keys[0].Algorithm != "RS256") {
		return nil, errors.New("unknown CircleCI signing key")
	}
	return keys[0].Key, nil
}

// Verify returns the pipeline run ID. V3's pipeline-id is the definition,
// shared by many runs, and cannot identify the job DRED dispatched.
func (c *CircleCI) Verify(ctx context.Context, raw string) (string, error) {
	if len(raw) > 16384 || strings.Count(raw, ".") != 2 {
		return "", errors.New("invalid job token")
	}
	t, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil || len(t.Headers) != 1 || t.Headers[0].KeyID == "" {
		return "", errors.New("invalid job header")
	}
	key, err := c.key(ctx, t.Headers[0].KeyID)
	if err != nil {
		return "", err
	}
	var std jwt.Claims
	var claims struct {
		Org          string `json:"oidc.circleci.com/org-id"`
		Project      string `json:"oidc.circleci.com/project-id"`
		Source       string `json:"oidc.circleci.com/checkout-source"`
		Ref          string `json:"oidc.circleci.com/checkout-ref"`
		ConfigSource string `json:"oidc.circleci.com/config-source"`
		ConfigRef    string `json:"oidc.circleci.com/config-ref"`
		SSH          *bool  `json:"oidc.circleci.com/ssh-rerun"`
		Run          string `json:"oidc.circleci.com/run-id"`
		Job          string `json:"oidc.circleci.com/job-id"`
	}
	if err := t.Claims(key, &std, &claims); err != nil {
		return "", errors.New("invalid CircleCI signature or claims")
	}
	expected := jwt.Expected{Issuer: c.issuer, AnyAudience: jwt.Audience{c.cfg.Org}, Time: time.Now()}
	if std.Expiry == nil || std.IssuedAt == nil || len(std.Audience) != 1 || std.ValidateWithLeeway(expected, 0) != nil {
		return "", errors.New("invalid CircleCI issuer, audience or lifetime")
	}
	if claims.Org != c.cfg.Org || claims.Project != c.cfg.Project || !strings.HasPrefix(std.Subject, "org:"+c.cfg.Org+":project:"+c.cfg.Project+":user:") {
		return "", errors.New("unexpected CircleCI project")
	}
	if claims.Source != c.cfg.Source || claims.ConfigSource != c.cfg.Source || claims.Ref != "refs/heads/main" || claims.ConfigRef != claims.Ref {
		return "", errors.New("untrusted CircleCI checkout or configuration")
	}
	if claims.SSH == nil || *claims.SSH || !config.CircleID(claims.Run) || !config.CircleID(claims.Job) {
		return "", errors.New("invalid CircleCI job or SSH rerun")
	}
	return claims.Run, nil
}
