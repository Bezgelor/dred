package auth

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"dred/internal/config"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	actionsIssuer = "https://token.actions.githubusercontent.com"
	// The one workflow file allowed to claim builds.
	actionsWorkflow = "/.github/workflows/native-mod.yml@refs/heads/main"
)

// Actions verifies GitHub Actions workload identities, independently of DRED user sign-in.
// Every repository on GitHub shares this issuer, so the claims decide which job is trusted.
type Actions struct {
	cfg            config.Actions
	audience, jwks string
	client         *http.Client
	mu             sync.Mutex
	keys           jose.JSONWebKeySet
	fetched        time.Time
}

// NewActions trusts tokens the configured repository requests for audience, this DRED's own origin.
func NewActions(cfg config.Actions, audience string) *Actions {
	return &Actions{cfg: cfg, audience: audience, jwks: actionsIssuer + "/.well-known/jwks",
		client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (a *Actions) key(ctx context.Context, kid string) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Bound refreshes even when an unauthenticated caller supplies arbitrary key IDs.
	age := time.Since(a.fetched)
	if age >= time.Hour || (age >= time.Minute && len(a.keys.Key(kid)) == 0) {
		a.fetched = time.Now()
		var set jose.JSONWebKeySet
		if err := getJSON(ctx, a.client, a.jwks, &set); err != nil {
			a.keys = jose.JSONWebKeySet{}
			return nil, errors.New("GitHub Actions signing keys unavailable")
		}
		a.keys = set
	}
	keys := a.keys.Key(kid)
	if len(keys) != 1 || !keys[0].IsPublic() || (keys[0].Use != "" && keys[0].Use != "sig") || (keys[0].Algorithm != "" && keys[0].Algorithm != "RS256") {
		return nil, errors.New("unknown GitHub Actions signing key")
	}
	return keys[0].Key, nil
}

// Verify returns the ID of the workflow run DRED dispatched.
func (a *Actions) Verify(ctx context.Context, raw string) (string, error) {
	if len(raw) > 16384 || strings.Count(raw, ".") != 2 {
		return "", errors.New("invalid job token")
	}
	t, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil || len(t.Headers) != 1 || t.Headers[0].KeyID == "" {
		return "", errors.New("invalid job header")
	}
	key, err := a.key(ctx, t.Headers[0].KeyID)
	if err != nil {
		return "", err
	}
	var std jwt.Claims
	var claims struct {
		Repository   string `json:"repository"`
		RepositoryID string `json:"repository_id"`
		Ref          string `json:"ref"`
		Workflow     string `json:"workflow_ref"`
		JobWorkflow  string `json:"job_workflow_ref"`
		Event        string `json:"event_name"`
		Runner       string `json:"runner_environment"`
		Run          string `json:"run_id"`
	}
	if err := t.Claims(key, &std, &claims); err != nil {
		return "", errors.New("invalid GitHub Actions signature or claims")
	}
	expected := jwt.Expected{Issuer: actionsIssuer, AnyAudience: jwt.Audience{a.audience}, Time: time.Now()}
	// The job asks for this token just before sending it, so allow for clocks that differ a little.
	if std.Expiry == nil || std.IssuedAt == nil || len(std.Audience) != 1 || std.ValidateWithLeeway(expected, 30*time.Second) != nil {
		return "", errors.New("invalid GitHub Actions issuer, audience or lifetime")
	}
	// The ID outlives a rename and is never given to another repository.
	if claims.RepositoryID != strconv.FormatInt(a.cfg.RepositoryID, 10) || claims.Repository != a.cfg.Repository {
		return "", errors.New("unexpected GitHub repository")
	}
	if workflow := a.cfg.Repository + actionsWorkflow; claims.Ref != "refs/heads/main" || claims.Workflow != workflow || claims.JobWorkflow != workflow {
		return "", errors.New("untrusted GitHub Actions workflow or branch")
	}
	if claims.Event != "workflow_dispatch" || claims.Runner != "github-hosted" || !config.RunID(claims.Run) {
		return "", errors.New("invalid GitHub Actions event, runner or run")
	}
	return claims.Run, nil
}
