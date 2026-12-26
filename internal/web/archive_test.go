package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/config"
)

func TestArchiveAddon(t *testing.T) {
	ctx := context.Background()
	ff := &fakeForge{private: map[string]bool{}}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects"}
	})
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	const id = "bezgelor-field-kit"
	const page = "/p/" + id
	const api = "/api/v1/projects/" + id
	const version = "/v/1.1.14"
	f := url.Values{"id": {id}, "name": {"Bezgelor Field Kit"}, "kind": {"addon"}, "license": {"AGPL-3.0-only"}, "state": {"listed"}, "host": {"forge"}}
	if resp, body := staff.post("/projects", f); resp.StatusCode != 303 {
		t.Fatalf("create %d %s", resp.StatusCode, body)
	}
	zip := fieldKitZip(t, "1.1.14", "release")
	for _, data := range [][]byte{zip, fieldKitZip(t, "1.2.0", "beta")} {
		if resp, body := staff.upload(id, data, nil); resp.StatusCode != 303 {
			t.Fatalf("upload %d %s", resp.StatusCode, body)
		}
	}
	if resp, _ := staff.post(page+"/v/1.2.0/withdraw", url.Values{"reason": {"broken version"}}); resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	if _, body := staff.get(page + "/edit"); !strings.Contains(body, "Archive addon") || !strings.Contains(body, `name="archive_reason"`) {
		t.Error("archive control missing")
	}
	f = url.Values{"archive_action": {"archive"}}
	other := a.browser()
	other.signIn("stub", a.stub, "player-7")
	other.enrol("player-7")
	if resp, _ := other.post(page+"/edit", url.Values{"archive_action": {"archive"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-owner archive returned %d", resp.StatusCode)
	}
	if resp, _ := staff.post(page+"/edit", url.Values{"archive_action": {"archive"}, "csrf": {"bad"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("missing CSRF protection %d", resp.StatusCode)
	}
	f.Set("archive_reason", strings.Repeat("x", 501))
	if resp, _ := staff.post(page+"/edit", f); resp.StatusCode != 422 {
		t.Errorf("long reason %d", resp.StatusCode)
	}
	f.Set("archive_reason", "  Replaced by <client>  ")
	ff.seen(func(f *fakeForge) { f.down = true })
	if resp, _ := staff.post(page+"/edit", f); resp.StatusCode != 503 {
		t.Errorf("forge offline %d", resp.StatusCode)
	}
	if p, _ := a.store.Project(ctx, id); p.State != catalog.StateListed {
		t.Fatal("archived despite forge failure")
	}
	ff.seen(func(f *fakeForge) { f.down = false })
	p0, _ := a.store.Project(ctx, id)
	if err := a.srvr.saveProject(ctx, p0, catalog.StateArchived, func() error { return catalog.ErrNameTaken }); err != catalog.ErrNameTaken {
		t.Fatalf("save error: %v", err)
	}
	ff.seen(func(f *fakeForge) {
		if f.archived[id] {
			t.Error("failed save left hosted source read-only")
		}
	})
	if resp, body := staff.post(page+"/edit", f); resp.StatusCode != 303 {
		t.Fatalf("archive %d %s", resp.StatusCode, body)
	}
	ff.seen(func(f *fakeForge) {
		if !f.archived[id] || f.private[id] {
			t.Error("source must be public and read-only")
		}
	})
	for _, path := range []string{page, page + version} {
		resp, body := anon.get(path)
		if resp.StatusCode != 200 || !strings.Contains(body, "Replaced by &lt;client&gt;") || strings.Contains(body, "/download") || strings.Contains(body, "dred://install/") {
			t.Errorf("archived page %s", path)
		}
	}
	for _, path := range []string{page + version + "/download", api + "/releases/1.1.14"} {
		if resp, _ := anon.get(path); resp.StatusCode != 410 {
			t.Errorf("%s returned %d", path, resp.StatusCode)
		}
	}
	for _, path := range []string{api, "/api/v1/projects?archived=1", api + "/releases"} {
		resp, body := anon.get(path)
		if resp.StatusCode != http.StatusOK || strings.Contains(body, `"latest"`) || strings.Contains(body, `"file"`) || strings.Contains(body, `"published"`) {
			t.Errorf("app still offers %s", path)
		}
	}
	for _, path := range []string{"/", "/projects", "/api/v1/projects?q=bezgelor"} {
		if _, body := anon.get(path); strings.Contains(body, id) {
			t.Errorf("archived addon appears in %s", path)
		}
	}
	if _, body := anon.get("/projects?archived=1"); !strings.Contains(body, page) || strings.Contains(body, page+version+"/download") || strings.Contains(body, "dred://install/"+id) {
		t.Error("browse offers archive")
	}
	if _, body := staff.get(page + "/edit"); !strings.Contains(body, "Restore addon") {
		t.Error("restore control missing")
	}
	for _, path := range []string{"/upload", "/import", "/tokens"} {
		if resp, _ := staff.get(page + path); resp.StatusCode != 409 {
			t.Errorf("archived %s %d", path, resp.StatusCode)
		}
	}
	if resp, _ := staff.upload(id, fieldKitZip(t, "2.0.0", "release"), nil); resp.StatusCode != 409 {
		t.Errorf("archived upload %d", resp.StatusCode)
	}
	if resp, _ := staff.post(page+"/edit", url.Values{"name": {"Stale edit"}, "license": {"MIT"}, "state": {"listed"}}); resp.StatusCode != http.StatusConflict {
		t.Error("stale edit could restore")
	}
	if resp, _ := other.post(page+"/edit", url.Values{"archive_action": {"restore"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-owner restore returned %d", resp.StatusCode)
	}
	f = url.Values{"archive_action": {"restore"}}
	ff.seen(func(f *fakeForge) { f.down = true })
	if resp, _ := staff.post(page+"/edit", f); resp.StatusCode != 503 {
		t.Errorf("forge offline on restore %d", resp.StatusCode)
	}
	if resp, _ := anon.get(page + version + "/download"); resp.StatusCode != 410 {
		t.Error("restored despite forge failure")
	}
	ff.seen(func(f *fakeForge) { f.down = false })
	if resp, body := staff.post(page+"/edit", f); resp.StatusCode != 303 {
		t.Fatalf("restore %d %s", resp.StatusCode, body)
	}
	ff.seen(func(f *fakeForge) {
		if f.archived[id] {
			t.Error("source still archived")
		}
	})
	if resp, body := anon.get(page + version + "/download"); resp.StatusCode != 200 || !bytes.Equal([]byte(body), zip) {
		t.Error("original download not restored")
	}
	if resp, _ := anon.get(page + "/v/1.2.0/download"); resp.StatusCode != 410 {
		t.Error("previous withdrawal lost")
	}
	_, body := anon.get(api)
	var p apiProject
	if json.Unmarshal([]byte(body), &p) != nil || p.Latest["release"] != "1.1.14" || len(p.Latest) != 1 || strings.Contains(body, "Replaced by") {
		t.Errorf("restored API %s", body)
	}
}
