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

func TestCircleCI(t *testing.T) {
	const org = "00000000-1111-2222-3333-444444444444"
	const project = "00000000-1111-2222-3333-555555555555"
	const run = "00000000-1111-2222-3333-666666666666"
	const job = "00000000-1111-2222-3333-777777777777"
	const repo = "github.com/Example/dred"
	const prefix = "oidc.circleci.com/"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "one", Use: "sig", Algorithm: "RS256"}}})
	}))
	defer jwks.Close()
	c := NewCircleCI(config.CircleCI{Org: org, Project: project, Source: repo})
	c.jwks = jwks.URL
	now := time.Now()
	claims := map[string]any{
		"iss": "https://oidc.circleci.com/org/" + org,
		"sub": "org:" + org + ":project:" + project + ":user:" + job + ":checkout-source:" + repo + ":checkout-ref:refs/heads/main:config-source:" + repo + ":config-ref:refs/heads/main",
		"aud": []string{org}, "exp": now.Add(time.Hour).Unix(), "iat": now.Unix(),
		prefix + "org-id":          org,
		prefix + "project-id":      project,
		prefix + "run-id":          run,
		prefix + "job-id":          job,
		prefix + "pipeline-id":     project,
		prefix + "ssh-rerun":       false,
		prefix + "checkout-source": repo,
		prefix + "config-source":   repo,
		prefix + "config-ref":      "refs/heads/main",
		prefix + "checkout-ref":    "refs/heads/main",
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, new(jose.SignerOptions).WithHeader("kid", "one"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		field string
		value any
	}{
		{"", nil}, {"iss", "https://example.org"}, {"sub", "other"}, {"aud", "other"}, {"exp", now.Add(-time.Minute).Unix()}, {"exp", nil}, {"iat", nil}, {"iat", now.Add(time.Hour).Unix()},
		{prefix + "org-id", job},
		{prefix + "project-id", job},
		{prefix + "run-id", nil},
		{prefix + "job-id", nil},
		{prefix + "ssh-rerun", true},
		{prefix + "ssh-rerun", nil},
		{prefix + "config-source", "github.com/fork/dred"},
		{prefix + "checkout-source", "github.com/fork/dred"},
		{prefix + "checkout-ref", "refs/heads/test"},
		{prefix + "config-ref", "refs/heads/test"},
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
		got, err := c.Verify(context.Background(), raw)
		if tc.field == "" {
			if err != nil || got != run {
				t.Fatalf("valid job: %s %v", got, err)
			}
			if _, err = c.Verify(context.Background(), raw[:strings.LastIndex(raw, ".")]+".AAAA"); err == nil {
				t.Fatal("invalid signature")
			}
		} else if err == nil {
			t.Errorf("accepted %s=%v", tc.field, tc.value)
		}
	}
}
