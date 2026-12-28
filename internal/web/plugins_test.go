package web

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dred/internal/config"
	"dred/internal/plugins"
	"dred/internal/signing"
)

func TestPluginRelease(t *testing.T) {
	manifest, err := os.ReadFile("../../scripts/plugins/legacy/bezgelor-server.json")
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "app"), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "app", "latest.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	a := newApp(t, func(c *config.Config) { c.DataDir = data })
	owner := addLocal(t, a, "Kaihanga", "a-test-password")
	if _, err := (&projectForm{ID: "forged", Kind: "plugin", Name: "Forged", License: "MIT", State: "listed"}).validate(true); err == nil {
		t.Fatal("accepted a plugin through project submission")
	}
	if _, err := plugins.Publish(context.Background(), a.store, a.blobs, a.now(), nil, owner, manifest); err == nil {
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
		created, err := plugins.Publish(context.Background(), a.store, a.blobs, a.now(), sg, owner, manifest)
		if err != nil || created != (i == 0) {
			t.Fatal(created, err)
		}
	}
	b := a.browser()
	for _, path := range []string{"/p/local-server", "/p/local-server/v/1.0.1"} {
		if resp, _ := b.get(path); resp.StatusCode != 404 {
			t.Errorf("retired URL %s got %d", path, resp.StatusCode)
		}
	}
	_, page := b.get("/p/bezgelor-server")
	for _, want := range []string{"Kaihanga", "AGPL-3.0", "Get server helper", "dred://install/bezgelor-server", "/p/bezgelor-server/v/1.0.1"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(page, "/p/local-server") {
		t.Error("retired address in project page")
	}

	var list struct{ Projects []apiProject }
	apiGet(t, b, "/api/v1/projects?kind=plugin&api=16", 200, &list)
	if len(list.Projects) != 1 || list.Projects[0].Kind != "plugin" || len(list.Projects[0].Owners) != 1 || list.Projects[0].Author != "Kaihanga" || !strings.HasSuffix(list.Projects[0].Links.Page, "/p/bezgelor-server") || list.Projects[0].ID != "bezgelor-server" {
		t.Fatalf("projects: %+v", list)
	}
	if _, body := b.get("/"); !strings.Contains(body, `href="/projects?kind=plugin">DRED Plugins</a>`) {
		t.Error("missing DRED Plugins link on the home page")
	}
	var versions struct{ Releases []apiRelease }
	apiGet(t, b, "/api/v1/projects/bezgelor-server/releases", 200, &versions)
	if len(versions.Releases) != 1 || versions.Releases[0].Channel != "beta" || versions.Releases[0].MinDred != "0.2.1" || versions.Releases[0].Signed == nil {
		t.Fatalf("releases: %+v", versions)
	}
	for path, want := range map[string]string{
		"/projects?kind=plugin&view=cards": "DRED 0.2.1+",
		"/projects?kind=plugin":            "Bezgelor Server",
		"/p/bezgelor-server":               "DRED Plugins",
		"/p/bezgelor-server/v/1.0.1":       "DRED 0.2.1",
	} {
		resp, body := b.get(path)
		if resp.StatusCode != 200 || !strings.Contains(body, want) || (path != "/p/bezgelor-server/v/1.0.1" && !strings.Contains(body, ">Beta</span>")) {
			t.Errorf("%s: %d missing %s", path, resp.StatusCode, want)
		}
	}
	for ua, code := range map[string]int{"": 426, "dred-app/0.1.2": 426, "dred-app/0.2": 426, "dred-app/0.2.0": 426, "dred-app/0.2.1": 200, "dred-app/0.10.0": 200} {
		req, _ := http.NewRequest("GET", a.srv.URL+"/p/bezgelor-server/v/1.0.1/download", nil)
		req.Header.Set("User-Agent", ua)
		resp, _ := b.do(req)
		if resp.StatusCode != code || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
			t.Errorf("%q: %d, %v", ua, resp.StatusCode, resp.Header)
		}
	}

	nexus, err := os.ReadFile("../../scripts/plugins/legacy/nexus-forever.json")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := plugins.Publish(context.Background(), a.store, a.blobs, a.now(), sg, owner, nexus); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for ua, code := range map[string]int{"dred-app/0.2.2": 426, "dred-app/0.2.3": 200} {
		req, _ := http.NewRequest("GET", a.srv.URL+"/p/nexus-forever/v/0.1.1/download", nil)
		req.Header.Set("User-Agent", ua)
		if resp, _ := b.do(req); resp.StatusCode != code {
			t.Errorf("NexusForever for %q returned %d", ua, resp.StatusCode)
		}
	}
	_, nexusPage := b.get("/p/nexus-forever")
	for _, want := range []string{"NexusForever Server", "Beta", "Erlang", "AGPL-3.0", "a5befcbc474887e510721c5a7ca878f13e877925"} {
		if !strings.Contains(nexusPage, want) {
			t.Errorf("NexusForever page missing %q", want)
		}
	}

	// Updating a signed package also updates the catalogue, keeping its URL and owners.
	next := strings.Replace(string(manifest), "Bezgelor Server", "Private Worlds", 1)
	publish := func(body string) (bool, error) {
		return plugins.Publish(context.Background(), a.store, a.blobs, a.now(), sg, owner, []byte(body))
	}
	if _, err := publish(next); err == nil {
		t.Fatal("permitted changing an existing release")
	}
	if ok, err := publish(strings.Replace(next, "1.0.1", "1.0.2", 1)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := publish(string(manifest)); err != nil || ok {
		t.Fatal(ok, err)
	}
	project, err := a.store.Project(context.Background(), "bezgelor-server")
	if err != nil || project.Name != "Private Worlds" || len(project.Owners) != 1 || project.Owners[0].ID != owner.ID {
		t.Fatal("package rename did not preserve ownership and update the listing", err)
	}
}

func TestDeclaredPluginRuntime(t *testing.T) {
	a := newApp(t, nil)
	owner := addLocal(t, a, "Kaihanga", "a-test-password")
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sg, err := signing.NewService(key, t.TempDir()+"/sign.log")
	if err != nil {
		t.Fatal(err)
	}
	defer sg.Close()
	publish := func(m string) (bool, error) {
		return plugins.Publish(context.Background(), a.store, a.blobs, a.now(), sg, owner, []byte(m))
	}
	for _, name := range []string{"nexus-forever", "bezgelor-server"} {
		raw, err := os.ReadFile("../../scripts/plugins/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		m := string(raw)
		for before, after := range map[string]string{
			"https://dred.bezgelor.com/runtimes/": "https://example.org/",
			`"clientOnPlay":`:                     `"command":`,
			`"publicKey": "`:                      `"publicKey": "bad`,
			`"executable": "`:                     `"executable": "../`,
			`"minDred": "0.2.4"`:                  `"minDred": "0.2.3"`,
			"runtime.manage":                      "unknown",
		} {
			if _, err := publish(strings.Replace(m, before, after, 1)); err == nil {
				t.Errorf("%s accepted %s", name, after)
			}
		}
		if ok, err := publish(m); err != nil || !ok {
			t.Fatalf("%s rejected: %v", name, err)
		}
	}
}
