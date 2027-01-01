package web

import (
	"net/url"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/config"
)

func TestComponentOwnersAndOffers(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	ctx := t.Context()
	maker, owner, anon := a.browser(), a.browser(), a.browser()
	maker.signIn("stub", a.stub, "player-7")
	maker.enrol("player-7")
	owner.signInStaff()
	createFieldKit(t, owner, "listed")
	id := maker.viewer().User.ID
	project := catalog.Project{ID: "render", Kind: catalog.KindNative, ForgeRepo: "projects/render", Name: "Renderer", State: catalog.StateListed}
	if err := a.store.CreateProject(ctx, project, []int64{id}); err != nil {
		t.Fatal(err)
	}
	const component = "/p/render/components"
	const parent = "/p/bezgelor-field-kit/components"
	post := func(b *browser, path string, form url.Values, expected int) {
		t.Helper()
		form.Del("csrf")
		if resp, body := b.post(path, form); resp.StatusCode != expected {
			t.Fatalf("%s got %d, want %d: %.300s", path, resp.StatusCode, expected, body)
		}
	}
	settings := url.Values{"setting": {"component"}, "windows": {"on"}, "enabled": {"on"}, "conflicts": {"../bad.dll"}}
	post(maker, component, settings, 422)
	settings.Set("conflicts", "extra/render.dll\r\nextra/companion.dll")
	post(maker, component, settings, 303)
	if resp, body := maker.get("/p/render/edit"); resp.StatusCode != 200 || !strings.Contains(body, "extra/render.dll\nextra/companion.dll") {
		t.Fatalf("component settings %d %.200s", resp.StatusCode, body)
	}
	if resp, _ := anon.get("/p/render"); resp.StatusCode != 404 {
		t.Fatal("component has a standalone listing")
	}
	var list struct{ Total int }
	apiGet(t, anon, "/api/v1/projects?q=render&kind=native", 200, &list)
	if list.Total != 0 {
		t.Fatal("component visible in catalogue")
	}
	if _, body := owner.get("/p/bezgelor-field-kit/edit"); !strings.Contains(body, "Offer Renderer with Bezgelor Field Kit") {
		t.Fatal("no recommendation controls")
	}
	form := url.Values{"setting": {"offer"}, "enabled": {"on"}, "id": {"render"}, "linux": {"on"}, "preselected": {"on"}, "description": {"Improves light."}}
	post(maker, parent, form, 403)
	post(owner, parent, form, 422)
	post(owner, parent, settings, 422)
	settings.Set("linux", "on")
	post(maker, component, settings, 303)
	post(owner, parent, form, 303)
	offers := func() []catalog.ComponentOffer {
		var p apiProject
		apiGet(t, anon, "/api/v1/projects/bezgelor-field-kit", 200, &p)
		return p.Components
	}
	if len(offers()) != 0 {
		t.Fatal("unpublished component offered")
	}
	ver, _ := catalog.ParseVersion("1.0.0")
	if _, err := a.store.CreateRelease(ctx, catalog.Release{ProjectID: "render", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: "00", FileSize: 1, FileName: "r.zip", State: catalog.ReleasePublished, UploadedBy: id, CreatedAt: a.now(), PublishedAt: a.now(), KeyID: "test", Signature: []byte("test")}); err != nil {
		t.Fatal(err)
	}
	if got := offers(); len(got) != 1 || !got[0].Preselected || got[0].Rules.Windows || !got[0].Rules.Linux || got[0].Description != "Improves light." {
		t.Fatalf("unexpected offer %+v", got)
	}
	settings.Del("linux")
	post(maker, component, settings, 303)
	if len(offers()) != 0 {
		t.Fatal("stale platform offered")
	}
	form.Set("id", "unregistered")
	post(owner, parent, form, 422)
	settings.Del("enabled")
	post(maker, component, settings, 303)
	if got, err := a.store.ComponentOffers(ctx, "bezgelor-field-kit", true); err != nil || len(got) > 0 {
		t.Fatal("disabled component retained", err)
	}
}
