package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dred/internal/config"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestActions(t *testing.T) {
	const repo = "Example/dred"
	const run = "52169799579"
	const audience = "https://dred.example.org"
	const workflow = repo + "/.github/workflows/native-mod.yml@refs/heads/main"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "one", Use: "sig", Algorithm: "RS256"}}})
	}))
	defer jwks.Close()
	a := NewActions(config.Actions{Repository: repo, RepositoryID: 1234}, audience)
	a.jwks = jwks.URL
	now := time.Now()
	claims := map[string]any{
		"iss": "https://token.actions.githubusercontent.com",
		"sub": "repo:Example@99/dred@1234:ref:refs/heads/main",
		"aud": audience, "exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(), "nbf": now.Add(-time.Minute).Unix(),
		"repository":         repo,
		"repository_id":      "1234",
		"ref":                "refs/heads/main",
		"workflow_ref":       workflow,
		"job_workflow_ref":   workflow,
		"event_name":         "workflow_dispatch",
		"runner_environment": "github-hosted",
		"run_id":             run,
		"run_attempt":        "1",
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, new(jose.SignerOptions).WithHeader("kid", "one"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		field string
		value any
	}{
		{"", nil}, {"iss", "https://example.org"}, {"aud", "https://github.com/Example"}, {"aud", []string{audience, "other"}},
		{"exp", now.Add(-time.Minute).Unix()}, {"exp", nil}, {"iat", nil}, {"iat", now.Add(time.Minute).Unix()}, {"nbf", now.Add(time.Hour).Unix()},
		{"repository", "fork/dred"},
		{"repository_id", "4321"},
		{"repository_id", nil},
		{"ref", "refs/heads/test"},
		{"ref", "refs/tags/main"},
		{"workflow_ref", repo + "/.github/workflows/desktop.yml@refs/heads/main"},
		{"workflow_ref", repo + "/.github/workflows/native-mod.yml@refs/heads/test"},
		{"job_workflow_ref", "fork/dred/.github/workflows/native-mod.yml@refs/heads/main"},
		{"job_workflow_ref", nil},
		{"event_name", "pull_request_target"},
		{"runner_environment", "self-hosted"},
		{"runner_environment", nil},
		{"run_id", nil},
		{"run_id", "../1"},
	} {
		old := claims[tc.field]
		if tc.field != "" {
			claims[tc.field] = tc.value
		}
		raw, err := jwt.Signed(signer).Claims(claims).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		claims[tc.field] = old
		got, err := a.Verify(context.Background(), raw)
		if tc.field == "" {
			if err != nil || got != run {
				t.Fatalf("valid job: %s %v", got, err)
			}
			if _, err = a.Verify(context.Background(), raw[:strings.LastIndex(raw, ".")]+".AAAA"); err == nil {
				t.Fatal("invalid signature")
			}
		} else if err == nil {
			t.Errorf("accepted %s=%v", tc.field, tc.value)
		}
	}
}
