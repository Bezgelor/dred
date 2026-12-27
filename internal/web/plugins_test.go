package web

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"strings"
	"testing"

	"dred/internal/plugins"
	"dred/internal/signing"
)

func TestPluginRelease(t *testing.T) {
	a := newApp(t, nil)
	if _, err := (&projectForm{ID: "forged", Kind: "plugin", Name: "Forged", License: "MIT", State: "listed"}).validate(true); err == nil {
		t.Fatal("accepted a plugin through project submission")
	}
	if _, err := plugins.Publish(context.Background(), a.store, a.blobs, a.now(), nil); err == nil {
		t.Fatal("published without a signer")
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sg, err := signing.NewService(key, t.TempDir()+"/sign.log")
	if err != nil {
		t.Fatal(err)
	}
	defer sg.Close()
	for i := 0; i < 2; i++ {
		created, err := plugins.Publish(context.Background(), a.store, a.blobs, a.now(), sg)
		if err != nil || created != (i == 0) {
			t.Fatal(created, err)
		}
	}
	b := a.browser()
	var list struct{ Projects []apiProject }
	apiGet(t, b, "/api/v1/projects?kind=plugin&api=16", 200, &list)
	if len(list.Projects) != 1 || list.Projects[0].Kind != "plugin" {
		t.Fatalf("projects: %+v", list)
	}
	if _, body := b.get("/"); !strings.Contains(body, `href="/projects?kind=plugin">DRED Plugins</a>`) {
		t.Error("missing DRED Plugins link on the home page")
	}
	var versions struct{ Releases []apiRelease }
	apiGet(t, b, "/api/v1/projects/local-server/releases", 200, &versions)
	if len(versions.Releases) != 1 || versions.Releases[0].Channel != "beta" || versions.Releases[0].MinDred != "0.2.0" || versions.Releases[0].Signed == nil {
		t.Fatalf("releases: %+v", versions)
	}
	for path, want := range map[string]string{
		"/projects?kind=plugin&view=cards": "DRED 0.2.0+",
		"/projects?kind=plugin":            "Bezgelor Server",
		"/p/local-server":                  "DRED Plugins",
		"/p/local-server/v/1.0.0":          "DRED 0.2.0",
	} {
		resp, body := b.get(path)
		if resp.StatusCode != 200 || !strings.Contains(body, want) || (path != "/p/local-server/v/1.0.0" && !strings.Contains(body, ">Beta</span>")) {
			t.Errorf("%s: %d missing %s", path, resp.StatusCode, want)
		}
	}
	for ua, code := range map[string]int{"": 426, "dred-app/0.1.2": 426, "dred-app/0.2": 426, "dred-app/0.2.0": 200, "dred-app/0.10.0": 200} {
		req, _ := http.NewRequest("GET", a.srv.URL+"/p/local-server/v/1.0.0/download", nil)
		req.Header.Set("User-Agent", ua)
		resp, _ := b.do(req)
		if resp.StatusCode != code || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
			t.Errorf("%q: %d, %v", ua, resp.StatusCode, resp.Header)
		}
	}
}
