package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/config"
)

func TestRecoverDrafts(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	author := a.browser()
	author.signIn("stub", a.stub, "player-7")
	author.enrol("player-7")
	other := a.browser()
	other.signIn("other", a.other, "o-2")
	other.enrol("o-2")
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

func TestOwnerCanListApprovedDraft(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	author, other, anon := a.browser(), a.browser(), a.browser()
	author.signIn("stub", a.stub, "player-7")
	author.enrol("player-7")
	other.signIn("other", a.other, "o-2")
	other.enrol("o-2")
	createFieldKit(t, author, "draft")
	const id = "bezgelor-field-kit"
	const path = "/p/" + id
	if _, body := author.get(path + "/edit"); !strings.Contains(body, `src="/static/project-images.js`) || !strings.Contains(body, "Save project details") || !strings.Contains(body, `href="#picture"`) {
		t.Error("missing image editor guidance")
	}
	if _, body := author.get(path); strings.Contains(body, "Make public") || !strings.Contains(body, "first release") {
		t.Error("missing first-release guidance or premature Make public button")
	}
	if resp, _ := author.upload(id, fieldKitZip(t, "1.3.0", "release"), map[string]string{"terms": "on"}); resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	if resp, _ := author.post(path+"/list", url.Values{}); resp.StatusCode != 409 {
		t.Errorf("held release: %d", resp.StatusCode)
	}
	v, _ := catalog.ParseVersion("1.3.0")
	rel, err := a.store.Release(t.Context(), id, v)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.ApproveRelease(t.Context(), rel.ID, a.now(), "", nil); err != nil {
		t.Fatal(err)
	}
	if _, body := author.get(path); !strings.Contains(body, "Make public") || !strings.Contains(body, `action="`+path+`/list"`) {
		t.Error("approved draft has no listing action")
	}
	for _, tc := range []struct {
		b    *browser
		vals url.Values
		want int
	}{
		{other, url.Values{}, 404}, {author, url.Values{"csrf": {"bad"}}, 403}, {author, url.Values{"name": {"Changed"}, "state": {"hidden"}}, 303}, {author, url.Values{}, 409},
	} {
		if r, _ := tc.b.post(path+"/list", tc.vals); r.StatusCode != tc.want {
			t.Errorf("list: got %d want %d", r.StatusCode, tc.want)
		}
	}
	for _, u := range []string{path, "/projects?q=Field", "/api/v1/projects/" + id} {
		if resp, body := anon.get(u); resp.StatusCode != 200 || !strings.Contains(body, "Bezgelor Field Kit") {
			t.Errorf("after listing %s: %d or missing name", u, resp.StatusCode)
		}
	}
	if err := a.store.SetProjectState(t.Context(), id, catalog.StateHidden); err != nil {
		t.Fatal(err)
	}
	if resp, _ := author.post(path+"/list", url.Values{}); resp.StatusCode != 409 {
		t.Errorf("hidden release: %d", resp.StatusCode)
	}
}
