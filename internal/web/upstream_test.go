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
	"dred/internal/github"
)

func TestUpstreamWarning(t *testing.T) {
	ctx := context.Background()
	responses := make(chan int, 1)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case status := <-responses:
			w.WriteHeader(status)
			fmt.Fprint(w, "[]")
		default:
			t.Error("unexpected GitHub check")
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer gh.Close()
	a := newApp(t, func(c *config.Config) { c.GitHub.API = gh.URL })
	staff := a.browser()
	staff.signInStaff()
	p := catalog.Project{ID: "tools", Name: "Tools", Kind: catalog.KindAddon, State: catalog.StateListed,
		Repo: "https://github.com/Maker/Tools", CreatedAt: a.now(), UpdatedAt: a.now()}
	if err := a.store.CreateProject(ctx, p, []int64{staff.viewer().User.ID}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		status int
		want   string
	}{
		{http.StatusServiceUnavailable, "DRED will retry next hour."},
		{http.StatusOK, ""},
		{http.StatusNotFound, "Maker/Tools is missing or private"},
	} {
		responses <- tt.status
		a.srvr.checkUpstreams(ctx)
		if len(responses) != 0 {
			t.Fatal("linked project was not checked")
		}
		_, body := staff.get("/staff/queue")
		if !strings.Contains(body, tt.want) || strings.Contains(body, "/p/tools/import") != (tt.want != "") {
			t.Errorf("GitHub HTTP %d: expected queue warning %q", tt.status, tt.want)
		}
		if strings.Contains(body, "clear the address") != (tt.status == http.StatusNotFound) {
			t.Errorf("GitHub HTTP %d: only a missing repository should suggest unlinking", tt.status)
		}
	}
	if resp, _ := staff.post("/p/tools/repo", url.Values{"repo": {""}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("unlink: %d", resp.StatusCode)
	}
	a.srvr.checkUpstreams(ctx)
	if _, body := staff.get("/staff/queue"); strings.Contains(body, "/p/tools/import") {
		t.Error("unlinked project still in queue")
	}
}

func TestUpstreamCheck(t *testing.T) {
	ctx := context.Background()
	ff := &buildForge{fakeForge: &fakeForge{private: map[string]bool{}}, onMain: true, missing: map[string]bool{}}
	forge := httptest.NewServer(ff)
	defer forge.Close()
	data := addonZip(t, zipEntry{"Mod/version.dll", "github dll"})
	downloads := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file" {
			downloads++
			w.Write(data)
			return
		}
		fmt.Fprintf(w, `[{"tag_name":"v0.1.9"},{"tag_name":"v1.0.0","assets":[{"name":"mod.zip","size":%d,"digest":"sha256:%s","browser_download_url":"http://%s/file"}]},{"tag_name":"v2.0.0","draft":true},{"tag_name":"test-issue1"},{"tag_name":"v1.1.0","prerelease":true}]`, len(data), sha256Hex(string(data)), r.Host)
	}))
	defer gh.Close()
	a := newApp(t, func(c *config.Config) {
		c.GitHub.API = gh.URL
		c.Forge = config.Forge{URL: forge.URL, Token: "forge-admin", Org: "projects", BuildOrg: "dred-ci", MirrorHosts: []string{"github.com"}}
	})
	staff := a.browser()
	staff.signInStaff()
	owner, err := a.store.UserByIdentity(ctx, "stub", "staff-1")
	if err != nil {
		t.Fatal(err)
	}
	l := Listing{ID: "shadows", Name: "Shadows", Author: "Maker", License: "MIT", Native: &ListedNative{Source: "https://github.com/Maker/shadows", Recipe: "meson-mingw64", ClientBuild: 16042, Files: []string{"build/version.dll -> version.dll"}}}
	if _, err := a.srvr.ImportListing(ctx, owner, l, nil, false); err != nil {
		t.Fatal(err)
	}
	// Automatic builds still run as the administrator who saved the recipe
	// after the original author takes over the listing.
	author := a.browser()
	author.signIn("stub", a.stub, "player-7")
	if err := a.store.AddProjectOwner(ctx, l.ID, author.viewer().User.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.store.RemoveProjectOwner(ctx, l.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	a.srvr.checkUpstreams(ctx)
	if _, body := staff.get("/staff/queue"); !strings.Contains(body, "v1.0.0") || !strings.Contains(body, "build-native") {
		t.Fatal("missing queued build")
	}
	var p apiProject
	apiGet(t, a.browser(), "/api/v1/projects/shadows", 200, &p)
	if len(p.Upstream) != 1 || p.Upstream[0].SHA256 != sha256Hex("github dll") || p.Upstream[0].Version != "1.0.0" || len(p.Latest) != 0 {
		t.Fatalf("wrong upstream data %+v", p)
	}
	a.srvr.cfg.Forge.HookSecret = strings.Repeat("s", 40)
	a.srvr.checkUpstreams(ctx)
	a.srvr.checkUpstreams(ctx)
	bs, err := a.store.Builds(ctx, "shadows", 5)
	if err != nil || len(bs) != 1 || bs[0].ActorID != owner.ID || bs[0].Tag != "v1.0.0" || downloads != 1 {
		t.Fatalf("builds %+v, downloads %d: %v", bs, downloads, err)
	}
	bs[0].State = "failed"
	bs[0].Message = "test build error"
	if err := a.store.UpdateBuild(ctx, bs[0]); err != nil {
		t.Fatal(err)
	}
	a.srvr.checkUpstreams(ctx)
	if _, body := staff.get("/staff/queue"); !strings.Contains(body, "test build error") {
		t.Error("failure missing")
	}
	if ff.syncs != 1 {
		t.Fatal("repeated failed build")
	}
}

func TestUpstreamArchive(t *testing.T) {
	for _, tt := range []struct {
		name    string
		entries []zipEntry
		want    bool
	}{
		{"one", []zipEntry{{"mod/version.dll", "dll"}, {"README", "text"}}, true},
		{"duplicate", []zipEntry{{"version.dll", "dll"}, {"nested/Version.dll", "dll"}}, false},
		{"missing", []zipEntry{{"other.dll", "dll"}}, false},
		{"unsafe", []zipEntry{{"../version.dll", "dll"}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := addonZip(t, tt.entries...)
			asset := github.Asset{Digest: "sha256:" + sha256Hex(string(data)), Size: int64(len(data))}
			_, err := upstreamDLL(data, asset, "version.dll")
			if (err == nil) != tt.want {
				t.Fatal(err)
			}
			asset.Digest = "sha256:" + strings.Repeat("0", 64)
			if _, err := upstreamDLL(data, asset, "version.dll"); err == nil {
				t.Fatal("bad digest accepted")
			}
		})
	}
}

func TestNativeCommand(t *testing.T) {
	s := Server{}
	s.cfg.Forge.NativeCommand = []string{"sh", "-c", `test "$#" -eq 0 && grep -q '"recipe":"meson-mingw64".*"token":"one-time"'`}
	if err := s.dispatchNative(context.Background(), "native-meson-mingw64.yml", map[string]string{"token": "one-time"}); err != nil {
		t.Fatal(err)
	}
	s.cfg.Forge.NativeCommand = []string{"false"}
	if err := s.dispatchNative(context.Background(), "native-meson-mingw64.yml", map[string]string{}); err == nil {
		t.Fatal("dispatcher failure lost")
	}
}

func TestUpstreamPin(t *testing.T) {
	old := catalog.UpstreamDLL{Version: "0.2.0", ClientBuild: 16042, Name: "version.dll", Archive: strings.Repeat("1", 64)}
	releases := []github.Release{{Tag: "v0.2.0", Assets: []github.Asset{{Name: "mod.zip", Digest: "sha256:" + strings.Repeat("2", 64)}}}}
	nb := catalog.NativeBuild{ClientBuild: 16042, Files: []catalog.NativeFile{{To: old.Name}}}
	files, msg := new(Server).upstreamFingerprints(context.Background(), github.Repo{}, nb, releases, []catalog.UpstreamDLL{old})
	if len(files) != 1 || files[0] != old || !strings.Contains(msg, "changed") {
		t.Fatalf("replaced archive: %+v %q", files, msg)
	}
}

func TestMirrorReleaseNotes(t *testing.T) {
	ctx := context.Background()
	commit := strings.Repeat("a", 40)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Maker/shadows/releases/tags/v1.2.3":
			fmt.Fprint(w, `{"tag_name":"v1.2.3","body":" **New** lighting. <script>bad()</script> ","assets":[{"browser_download_url":"https://example.org/mod.zip"}]}`)
		case "/repos/Maker/shadows/commits/refs/tags/v1.2.3":
			fmt.Fprint(w, commit)
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	a := newApp(t, func(c *config.Config) { c.GitHub.API = gh.URL })
	staff := a.browser()
	staff.signInStaff()
	owner := staff.viewer().User.ID
	p := catalog.Project{ID: "shadows", Name: "Shadows", Kind: catalog.KindNative, State: catalog.StateListed,
		Repo: "https://github.com/Maker/shadows", ForgeRepo: "projects/shadows", CreatedAt: a.now(), UpdatedAt: a.now()}
	if err := a.store.CreateProject(ctx, p, []int64{owner}); err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetNativeBuild(ctx, catalog.NativeBuild{ProjectID: p.ID, Recipe: "meson-mingw64", ClientBuild: 16042,
		Files: []catalog.NativeFile{{From: "build/version.dll", To: "version.dll"}}, UpdatedBy: owner, UpdatedAt: a.now()}); err != nil {
		t.Fatal(err)
	}
	b, err := a.store.CreateBuild(ctx, catalog.Build{ProjectID: p.ID, ActorID: owner, Version: "1.2.3", Tag: "v1.2.3", CommitSHA: commit, State: catalog.BuildRunning, CreatedAt: a.now()}, "test")
	if err != nil {
		t.Fatal(err)
	}
	data := addonZip(t, zipEntry{"build/version.dll", "MZ from forge"})
	rel, refused, err := a.srvr.publishNative(ctx, p, b, data)
	if err != nil || refused != nil || rel.State != catalog.ReleaseHeld || rel.Changelog != "**New** lighting. <script>bad()</script>" || len(rel.Files) != 1 || rel.Files[0].SHA256 != sha256Hex("MZ from forge") {
		t.Fatalf("held release notes %q, state %s, refused %v, error %v", rel.Changelog, rel.State, refused, err)
	}
	b.ReleaseID, b.State = rel.ID, catalog.BuildSucceeded
	if err := a.store.UpdateBuild(ctx, b); err != nil {
		t.Fatal(err)
	}
	gh.Close()
	page := "/p/shadows/v/1.2.3"
	if _, body := staff.get(page); !strings.Contains(body, "<strong>New</strong> lighting.") || strings.Contains(body, "<script>bad()") || !strings.Contains(body, `href="https://github.com/Maker/shadows/releases/tag/v1.2.3"`) {
		t.Error("missing safe Markdown or source in the review page")
	}
	staff.post(fmt.Sprintf("/staff/queue/%d", rel.ID), url.Values{"action": {"approve"}})
	var api apiRelease
	apiGet(t, a.browser(), "/api/v1/projects/shadows/releases/1.2.3", 200, &api)
	if api.Changelog != rel.Changelog {
		t.Error("missing stored notes in desktop API")
	}
	// The lookup is optional. The same review gate applies with GitHub offline.
	b.Tag, b.Version = "v1.2.4", "1.2.4"
	offline, refused, err := a.srvr.publishNative(ctx, p, b, addonZip(t, zipEntry{"build/version.dll", "MZ next"}))
	if err != nil || refused != nil || offline.State != catalog.ReleaseHeld || offline.Changelog != "" {
		t.Fatalf("offline release: state %s, refused %v, error %v", offline.State, refused, err)
	}
}

func TestReleaseChangelogLimit(t *testing.T) {
	want := strings.Repeat("a", 19999)
	if got := releaseChangelog(" \x00" + want + "🎉 extras"); got != want {
		t.Errorf("expected intact UTF-8 without NULs, got %d bytes", len(got))
	}
}
