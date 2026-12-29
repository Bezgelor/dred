package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/config"
)

func TestFailedBuildLog(t *testing.T) {
	ctx := context.Background()
	ff := &buildForge{fakeForge: &fakeForge{private: map[string]bool{}}, onMain: true, missing: map[string]bool{}}
	forge := httptest.NewServer(ff)
	defer forge.Close()
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.Forge = config.Forge{URL: forge.URL, Token: "forge-admin", Org: "projects", BuildOrg: "dred-ci", MirrorHosts: []string{"github.com"}}
	})
	admin, owner, stranger, mod := a.browser(), a.browser(), a.browser(), a.browser()
	admin.signIn("stub", a.stub, "staff-1")
	owner.signIn("stub", a.stub, "player-7")
	owner.enrol("player-7")
	stranger.signIn("other", a.other, "o-1")
	mod.signIn("other", a.other, "o-2")
	mod.enrol("o-2")
	if err := a.store.GrantRole(ctx, mod.viewer().User.ID, catalog.RoleModerate, admin.viewer().User.ID); err != nil {
		t.Fatal(err)
	}
	l := Listing{ID: "shadows", Name: "Shadows", Author: "Maker", License: "MIT", Native: &ListedNative{Source: "https://github.com/Maker/shadows", Recipe: "meson-mingw64", ClientBuild: 16042, Files: []string{"build/version.dll -> version.dll"}}}
	if _, err := a.srvr.ImportListing(ctx, admin.viewer().User, l, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := a.store.AddProjectOwner(ctx, l.ID, owner.viewer().User.ID); err != nil {
		t.Fatal(err)
	}
	// Hand the listing to its author. The administrator still operates the runner.
	if err := a.store.RemoveProjectOwner(ctx, l.ID, admin.viewer().User.ID); err != nil {
		t.Fatal(err)
	}
	p, err := a.store.Project(ctx, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.SaveUpstream(ctx, p, catalog.UpstreamCheck{Tag: "v1.0.0", CheckedAt: a.now()}); err != nil {
		t.Fatal(err)
	}
	b, err := a.store.CreateBuild(ctx, catalog.Build{ProjectID: p.ID, Tag: "v1.0.0", CommitSHA: "commit-v1.0.0", Version: "1.0.0", ActorID: admin.viewer().User.ID, State: catalog.BuildRunning, CreatedAt: a.now()}, "old")
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/p/shadows/builds/%d", b.ID)
	logURL, retry := path+"/log", path+"/retry"
	if resp, _ := mod.get(logURL); resp.StatusCode != 404 {
		t.Errorf("no log: %d", resp.StatusCode)
	}
	const hostile = "</pre><script>alert(1)</script>"
	log := "hidden-first-line\n" + strings.Repeat("visible line\r\n", 39) + hostile + "\n"
	b.LogSHA256, _, err = a.blobs.Put(strings.NewReader(log), ".log")
	if err != nil {
		t.Fatal(err)
	}
	b.State, b.FinishedAt = catalog.BuildFailed, a.now()
	if err := a.store.UpdateBuild(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		who  *browser
		path string
		code int
	}{
		{"owner", owner, logURL, 200}, {"moderator", mod, logURL, 200}, {"stranger", stranger, logURL, 404},
		{"anonymous", a.browser(), logURL, 404}, {"wrong project", mod, strings.Replace(logURL, "shadows", "other", 1), 404},
		{"bad ID", mod, "/p/shadows/builds/oops/log", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := tc.who.get(tc.path)
			if resp.StatusCode != tc.code || (tc.code == 404 && strings.Contains(body, "visible line")) {
				t.Errorf("log response %d", resp.StatusCode)
			}
			if tc.code == 200 && (body != log || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff") {
				t.Error("expected private plain text")
			}
		})
	}
	if _, body := owner.get("/p/shadows/edit"); !strings.Contains(body, logURL) || strings.Contains(body, "native-form") {
		t.Error("owner must see build log without staff settings")
	}
	if resp, body := mod.get("/staff/queue"); resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body, logURL) || !strings.Contains(body, "&lt;script&gt;") || strings.Contains(body, hostile) || strings.Contains(body, "hidden-first-line") || strings.Count(body, "visible line") != 39 || !strings.Contains(body, "<details") || strings.Contains(body, retry) {
		t.Error("expected escaped, folded last 40 lines and link without retry")
	}
	a.srvr.cfg.Forge.Actions = &config.Actions{}
	a.srvr.cfg.Forge.NativeCommand = []string{"sh", "-ec", `cat >/dev/null; echo 12345678901`}
	if resp, _ := admin.post(retry, url.Values{}); resp.StatusCode != 303 || !strings.HasPrefix(resp.Header.Get("Location"), "/account/2fa") {
		t.Error("retry without second step")
	}
	admin.enrol("staff-1")
	createFieldKit(t, admin, "listed")
	if resp, _ := admin.get(strings.Replace(logURL, "shadows", "bezgelor-field-kit", 1)); resp.StatusCode != 404 {
		t.Error("log exposed under another real project")
	}
	if _, body := admin.get("/staff/queue"); !strings.Contains(body, retry) {
		t.Error("missing retry")
	}
	for _, who := range []*browser{mod, owner} {
		if resp, _ := who.post(retry, url.Values{}); resp.StatusCode != http.StatusForbidden {
			t.Errorf("non-admin retry: %d", resp.StatusCode)
		}
	}
	if resp, _ := admin.post(retry, url.Values{"csrf": {"bad"}}); resp.StatusCode != 403 {
		t.Errorf("bad CSRF: %d", resp.StatusCode)
	}
	if resp, _ := admin.post(retry, url.Values{}); resp.StatusCode != 303 || resp.Header.Get("Location") != "/staff/queue#upstream" {
		t.Errorf("retry: %d", resp.StatusCode)
	}
	if resp, _ := admin.post(retry, url.Values{}); resp.StatusCode != 409 {
		t.Errorf("duplicate retry: %d", resp.StatusCode)
	}
	run, err := a.store.Build(ctx, b.ID)
	if err != nil || run.State != catalog.BuildQueued || run.ReleaseID != 0 || run.LogSHA256 != "" {
		t.Fatal("retry did not queue a fresh attempt")
	}
	audit, err := a.store.AuditLog(ctx, 1, 0)
	if err != nil || len(audit) != 1 || audit[0].Action != "build.start" || audit[0].ActorID != admin.viewer().User.ID {
		t.Error("missing retry audit")
	}
}
