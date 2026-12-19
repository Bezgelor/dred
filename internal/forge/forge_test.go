package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// fake is a forge that knows organisations and repositories, and checks the token.
type fake struct {
	mu    sync.Mutex
	orgs  map[string]bool
	repos map[string]bool
	calls []string
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "token secret" {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/v1/version":
		w.Write([]byte(`{"version":"15.0.14"}`))
	case r.Method == "GET" && r.URL.Path == "/api/v1/orgs/projects":
		if !f.orgs["projects"] {
			http.NotFound(w, r)
		}
	case r.Method == "POST" && r.URL.Path == "/api/v1/orgs":
		f.orgs["projects"] = true
		w.WriteHeader(http.StatusCreated)
	case r.Method == "POST" && r.URL.Path == "/api/v1/orgs/projects/repos":
		var in struct {
			Name    string `json:"name"`
			License string `json:"license"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if in.License == "WTFPL-unknown" {
			// What Forgejo 15 answers for an id it has no template for.
			http.Error(w, `{"message":"initRepository: prepareRepoCommit: getLicense[WTFPL-unknown]: GetRepoInitFile[WTFPL-unknown]: file does not exist"}`, http.StatusInternalServerError)
			return
		}
		if f.repos[in.Name] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.repos[in.Name] = true
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(Repo{FullName: "projects/" + in.Name, HTMLURL: "https://git.example/projects/" + in.Name, DefaultBranch: "main"})
	case r.Method == "PATCH" && r.URL.Path == "/api/v1/repos/projects/field-kit":
		var in struct {
			Private *bool `json:"private"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if in.Private == nil || !*in.Private {
			http.Error(w, "want private", http.StatusBadRequest)
		}
	case r.Method == "DELETE" && r.URL.Path == "/api/v1/repos/projects/gone":
		delete(f.repos, "gone")
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func TestClient(t *testing.T) {
	ctx := context.Background()
	f := &fake{orgs: map[string]bool{}, repos: map[string]bool{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &Client{URL: srv.URL, Token: "secret", Org: "projects"}

	if v, err := c.Version(ctx); err != nil || v != "15.0.14" {
		t.Fatalf("version: %q %v", v, err)
	}
	if err := c.EnsureOrg(ctx); err != nil || !f.orgs["projects"] {
		t.Fatalf("ensure org: %v", err)
	}
	n := len(f.calls)
	if err := c.EnsureOrg(ctx); err != nil || len(f.calls) != n+1 {
		t.Errorf("a second ensure should only look: %v %v", err, f.calls[n:])
	}
	r, err := c.CreateRepo(ctx, "field-kit", "A kit", "MIT", true)
	if err != nil || r.FullName != "projects/field-kit" || r.DefaultBranch != "main" {
		t.Fatalf("create: %+v %v", r, err)
	}
	if _, err := c.CreateRepo(ctx, "field-kit", "", "MIT", false); !errors.Is(err, ErrExists) {
		t.Errorf("a taken name: %v", err)
	}
	if _, err := c.CreateRepo(ctx, "odd", "", "WTFPL-unknown", false); err != nil || !f.repos["odd"] {
		t.Errorf("a licence Forgejo has no template for: %v", err)
	}
	if err := c.SetPrivate(ctx, "field-kit", true); err != nil {
		t.Errorf("set private: %v", err)
	}
	if _, err := c.Repo(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing repo: %v", err)
	}
	f.repos["gone"] = true
	if err := c.DeleteRepo(ctx, "gone"); err != nil || f.repos["gone"] {
		t.Errorf("delete: %v", err)
	}
	if err := c.DeleteRepo(ctx, "never"); err != nil {
		t.Errorf("deleting what is not there: %v", err)
	}
	bad := &Client{URL: srv.URL, Token: "wrong", Org: "projects"}
	if _, err := bad.Version(ctx); err == nil {
		t.Errorf("a wrong token was accepted")
	}
}
