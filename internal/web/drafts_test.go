package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"dred/internal/config"
)

func TestRecoverDrafts(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	author := a.browser()
	author.signIn("stub", a.stub, "player-7")
	author.enrol("player-7")
	other := a.browser()
	other.signIn("stub", a.stub, "player-8")
	other.enrol("player-8")
	for _, id := range []string{"missing-one", "missing-two"} {
		if r, body := author.post("/projects", url.Values{"name": {id}, "id": {id}, "kind": {"addon"}, "license": {"MIT"}}); r.StatusCode != http.StatusSeeOther {
			t.Fatalf("create: %d %s", r.StatusCode, body)
		}
	}
	for _, path := range []string{"/account", "/projects/new"} {
		r, body := author.get(path)
		if r.StatusCode != 200 || !strings.Contains(body, "Your drafts") || !strings.Contains(body, `href="/p/missing-one"`) || !strings.Contains(body, `href="/p/missing-two"`) {
			t.Errorf("owner cannot resume drafts from %s", path)
		}
		if r, body := other.get(path); r.StatusCode != 200 || strings.Contains(body, "missing-one") || strings.Contains(body, "missing-two") {
			t.Errorf("another author's %s: %d or leaked draft", path, r.StatusCode)
		}
	}
	if _, body := author.get("/projects/new"); !strings.Contains(body, `data-draft-id="missing-one"`) {
		t.Error("no draft match for the availability check")
	}
	if _, body := author.post("/projects", url.Values{"name": {"missing-one"}, "id": {"missing-one"}, "kind": {"addon"}, "license": {"MIT"}}); !strings.Contains(body, `href="/p/missing-one"`) {
		t.Error("duplicate submit lost the recovery link")
	}
	if _, body := author.get("/p/missing-one"); !strings.Contains(body, "Your drafts") {
		t.Error("draft missing return instructions")
	}
}
