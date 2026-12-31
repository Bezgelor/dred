package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/signing"
)

const sampleRecipe = `{"format":1,"build":16042,"changes":[{"template":480,"race":13}]}`

const samplePatch = `{"format":2,"build":16042,"table":"Colors.tbl","changes":[{"operation":"clone","id":8,"source":2,"set":{"red":128}},{"operation":"update","id":4,"set":{"active":true}},{"operation":"delete","id":6}]}`

func TestClientDataSubmission(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	b, staff, anon := a.browser(), a.browser(), a.browser()
	staff.signInStaff()
	b.signIn("stub", a.stub, "player-7")
	b.enrol("player-7")
	_, html := b.get("/projects/new")
	if !strings.Contains(html, `value="client-data"`) {
		t.Fatal("missing Client Data option")
	}
	resp, _ := b.post("/projects", url.Values{"id": {"extra-choices"}, "kind": {"client-data"}, "name": {"Extra Choices"}, "license": {"MIT"}, "state": {"listed"}})
	if resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	_, html = b.get("/p/extra-choices/upload")
	if !strings.Contains(html, ".json") || strings.Contains(html, "toc.xml") {
		t.Fatal("expected recipe instructions")
	}
	fields := map[string]string{"version": "1.0.0", "channel": "beta", "terms": "on"}
	for _, bad := range []string{"game file", sampleRecipe + sampleRecipe, strings.Replace(sampleRecipe, "16042", "1", 1), strings.Replace(sampleRecipe, "480", "800", 1), strings.Replace(sampleRecipe, "480", "532", 1), strings.Replace(sampleRecipe, "13", "10", 1), strings.Replace(sampleRecipe, "13", "0", 1), strings.Replace(sampleRecipe, "13", `13,"offset":1`, 1)} {
		if resp, _ := b.upload("extra-choices", []byte(bad), fields); resp.StatusCode != 422 {
			t.Fatalf("bad recipe %s: %d", bad, resp.StatusCode)
		}
	}
	if resp, body := b.upload("extra-choices", []byte(sampleRecipe), fields); resp.StatusCode != 303 {
		t.Fatalf("upload %d %s", resp.StatusCode, body)
	}
	v, _ := catalog.ParseVersion("1.0.0")
	rel, err := a.store.Release(context.Background(), "extra-choices", v)
	if err != nil || rel.State != catalog.ReleaseHeld || !strings.Contains(rel.HoldReason, "480") {
		t.Fatalf("not held: %+v %v", rel, err)
	}
	if resp, _ := anon.get("/p/extra-choices"); resp.StatusCode != 404 {
		t.Fatal("draft leaked")
	}
	approve := func() int {
		r, _ := staff.post("/staff/queue/"+strconv.FormatInt(rel.ID, 10), url.Values{"action": {"approve"}})
		return r.StatusCode
	}
	if approve() != 503 {
		t.Fatal("allowed unsigned approval")
	}
	_, key, _ := ed25519.GenerateKey(nil)
	sg, err := signing.NewService(key, t.TempDir()+"/sign.log")
	if err != nil {
		t.Fatal(err)
	}
	defer sg.Close()
	a.srvr.SetSigner(sg)
	if code := approve(); code != 303 {
		t.Fatalf("approve %d", code)
	}
	verifyAPIRelease(t, a, "extra-choices", "1.0.0")
	for _, path := range []string{"/api/v1/projects?kind=client-data&api=16", "/projects?kind=client-data", "/projects?kind=client-data&api=16", "/p/extra-choices", "/p/extra-choices/v/1.0.0"} {
		if resp, body := anon.get(path); resp.StatusCode != 200 || !strings.Contains(body, "extra-choices") {
			t.Errorf("missing on %s", path)
		}
	}
	path := "/p/extra-choices/v/1.0.0/download"
	if resp, _ := anon.get(path); resp.StatusCode != 426 {
		t.Fatal("old app got a recipe")
	}
	req, _ := http.NewRequest("GET", a.srv.URL+path, nil)
	req.Header.Set("User-Agent", "dred-app/0.2.4")
	resp, body := anon.do(req)
	z, err := zip.NewReader(bytes.NewReader([]byte(body)), int64(len(body)))
	if err != nil || len(z.File) != 1 || z.File[0].Name != "client-data.json" {
		t.Fatalf("download %d: %v", resp.StatusCode, err)
	}
	f, _ := z.File[0].Open()
	defer f.Close()
	data, _ := io.ReadAll(f)
	if !strings.Contains(string(data), `"project":"extra-choices"`) || !strings.Contains(string(data), sampleRecipe) {
		t.Fatal(string(data))
	}
	if resp, _ := b.upload("extra-choices", []byte(sampleRecipe), fields); resp.StatusCode != 409 {
		t.Fatal("accepted duplicate version")
	}
	req, _ = http.NewRequest("GET", a.srv.URL+"/api/v1/projects", nil)
	req.Header.Set("User-Agent", "dred-app/0.2.3")
	if resp, body := anon.do(req); resp.StatusCode != 200 || strings.Contains(body, "extra-choices") {
		t.Fatal("old client received Client Data")
	}
	sample, err := os.ReadFile("../../app/e2e/fixtures/expanded-race-class-choices.json")
	if err != nil {
		t.Fatal(err)
	}
	fields["version"] = "1.1.0"
	if resp, _ := staff.upload("extra-choices", sample, fields); resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	v, _ = catalog.ParseVersion("1.1.0")
	rel, _ = a.store.Release(context.Background(), "extra-choices", v)
	if rel.State != catalog.ReleaseHeld {
		t.Fatal("staff skipped review")
	}

	resp, _ = b.post("/projects", url.Values{"id": {"colors"}, "kind": {"client-data"}, "name": {"Colors"}, "license": {"MIT"}, "state": {"listed"}})
	if resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	fields["version"] = "1.0.0"
	if resp, body := b.upload("colors", []byte(samplePatch), fields); resp.StatusCode != 303 {
		t.Fatalf("format 2 upload %d %s", resp.StatusCode, body)
	}
	v, _ = catalog.ParseVersion("1.0.0")
	rel, err = a.store.Release(context.Background(), "colors", v)
	if err != nil || rel.State != catalog.ReleaseHeld || !strings.Contains(rel.HoldReason, "Colors.tbl") || !strings.Contains(rel.HoldReason, "red") {
		t.Fatalf("missing review details: %+v %v", rel, err)
	}
	if code := approve(); code != 303 {
		t.Fatal(code)
	}
	verifyAPIRelease(t, a, "colors", "1.0.0")

	resp, _ = b.post("/projects", url.Values{"id": {"dictionary"}, "kind": {"client-data"}, "name": {"Dictionary"}, "license": {"MIT"}, "state": {"listed"}})
	if resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	if resp, body := b.upload("dictionary", dictionary(t, `{"17":"¡Hola!"}`), fields); resp.StatusCode != 303 {
		t.Fatalf("language upload %d %s", resp.StatusCode, body)
	}
	rel, err = a.store.Release(context.Background(), "dictionary", v)
	if err != nil || !rel.LanguagePack() || rel.State != catalog.ReleaseHeld || !strings.Contains(rel.HoldReason, "language pack") {
		t.Fatalf("expected held language pack: %+v %v", rel, err)
	}
	if code := approve(); code != 303 {
		t.Fatal(code)
	}
	verifyAPIRelease(t, a, "dictionary", "1.0.0")
	fields["version"] = "1.0.1"
	if resp, _ := b.upload("dictionary", []byte(samplePatch), fields); resp.StatusCode != 422 {
		t.Fatal("allowed a language pack to become a table patch")
	}
	for _, path := range []string{"/p/dictionary", "/p/dictionary/v/1.0.0"} {
		if resp, body := anon.get(path); resp.StatusCode != 200 || !strings.Contains(body, "Language Pack") {
			t.Errorf("missing pack label on %s", path)
		}
	}
	for _, tc := range []struct {
		version string
		status  int
	}{{"0.2.7", 426}, {"0.2.8", 200}} {
		req, _ := http.NewRequest("GET", a.srv.URL+"/p/dictionary/v/1.0.0/download", nil)
		req.Header.Set("User-Agent", "dred-app/"+tc.version)
		if resp, _ := anon.do(req); resp.StatusCode != tc.status {
			t.Errorf("DRED %s: %d", tc.version, resp.StatusCode)
		}
	}
}

func TestTablePatch(t *testing.T) {
	const input = samplePatch
	for _, tc := range []struct {
		from, to string
		valid    bool
	}{
		{"", "", true},
		{"Colors.tbl", "../Colors.tbl", false},
		{"Colors.tbl", "Colors.lua", false},
		{"clone", "write", false},
		{"128", "[128]", false},
		{"128", "null", false},
		{`"format":2`, `"format":2,"sha256":"123"`, false},
		{`"id":4,`, "", false},
		{`"id":4`, `"id":2000000`, false},
		{`"id":4`, `"id":0`, true},
		{"red", "ID", false},
		{`"id":4`, `"id":8`, false},
		{`"source":2`, `"offset":20`, false},
		{`"source":2`, `"source":8`, false},
		{`"id":6`, `"id":6,"set":{"x":1}`, false},
		{"16042", "16041", false},
		{"Colors.tbl", "CharacterCreation.tbl", false},
	} {
		data := strings.Replace(input, tc.from, tc.to, 1)
		in := publishInput{WantVersion: "1.0.0", Channel: "beta", Data: []byte(data)}
		_, review, err := packageRecipe(catalog.Project{ID: "colors"}, &in)
		if tc.valid != (err == nil) {
			t.Fatalf("%s: %v", data, err)
		}
		if err == nil && (!strings.Contains(review[0], "Colors.tbl") || !strings.Contains(review[0], "red")) {
			t.Fatal(review)
		}
	}
}
