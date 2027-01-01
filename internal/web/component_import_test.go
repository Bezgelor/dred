package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/github"
	"dred/internal/signing"
)

type componentTransport func(*http.Request) (*http.Response, error)

func (f componentTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testDLL() []byte {
	b := make([]byte, 128)
	copy(b, "MZ")
	b[60] = 64
	copy(b[64:], "PE\x00\x00\x64\x86")
	b[87], b[88], b[89] = 32, 11, 2
	return b
}

func componentTar(t *testing.T, data []byte, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		h := &tar.Header{Name: name, Size: int64(len(data)), Mode: 0644}
		if name == "link" {
			h.Typeflag = tar.TypeSymlink
			h.Linkname = "render.dll"
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data[:h.Size]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestComponentArchiveRefusals(t *testing.T) {
	b := testDLL()
	archive := componentTar(t, b, "render.dll")
	bad := bytes.Clone(archive)
	bad[len(bad)-1] ^= 1
	pins := map[string]string{"render.dll": fmt.Sprintf("%x", sha256.Sum256(b))}
	for name, data := range map[string][]byte{
		"missing": componentTar(t, b, "other.dll"), "link": componentTar(t, b, "render.dll", "link"),
		"unsafe": componentTar(t, b, "render.dll", "../escape"), "duplicate": componentTar(t, b, "render.dll", "Render.dll"),
		"bad trailer": bad, "concatenated": append(bytes.Clone(archive), archive...),
	} {
		if _, err := componentDLLs(data, pins, 1024); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if _, err := componentDLLs(archive, pins, 4); err == nil {
		t.Error("ignored upload limit")
	}
	b[68] = 0x4c
	pins["render.dll"] = fmt.Sprintf("%x", sha256.Sum256(b))
	if _, err := componentDLLs(componentTar(t, b, "render.dll"), pins, 1024); err == nil {
		t.Error("accepted x86")
	}
	for _, line := range []string{"a.dll -> b.dll", pins["render.dll"] + " a.dll -> b.exe", pins["render.dll"] + " a.dll -> ../b.dll"} {
		if _, _, err := componentPins(line); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}

func TestStaffUpstreamComponent(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	ctx := t.Context()
	owner, staff, player := a.browser(), a.browser(), a.browser()
	owner.signIn("stub", a.stub, "player-7")
	owner.enrol("player-7")
	staff.signInStaff()
	p := catalog.Project{ID: "render", Kind: catalog.KindNative, ForgeRepo: "projects/render", Name: "Renderer", State: catalog.StateListed}
	if err := a.store.CreateProject(ctx, p, []int64{owner.viewer().User.ID}); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := signing.NewService(key, filepath.Join(t.TempDir(), "sign.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer signer.Close()
	a.srvr.SetSigner(signer)
	const repo = "https://github.com/example/render"
	const tag = "v1.0.1"
	const asset = "render.tar.gz"
	const download = repo + "/releases/download/" + tag + "/" + asset
	b := testDLL()
	original := componentTar(t, b, "x64/render.dll", "other.dll")
	digest := fmt.Sprintf("%x", sha256.Sum256(original))
	dll := fmt.Sprintf("%x", sha256.Sum256(b))
	release := github.Release{Tag: tag, HTMLURL: repo + "/releases/tag/" + tag, Assets: []github.Asset{{ID: 23, Name: asset, Size: int64(len(original)), Digest: "sha256:" + digest, DownloadURL: download}}}
	data := original
	a.srvr.gh = &github.Client{API: "https://api.github.com", Token: "must-stay-private", HTTP: &http.Client{Transport: componentTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" {
			t.Error("token sent to public upstream")
		}
		var raw []byte
		switch r.URL.String() {
		case "https://api.github.com/repos/example/render/releases?per_page=30":
			raw, _ = json.Marshal([]github.Release{release})
		case download:
			raw = data
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	})}}
	const path = "/p/render/components/import"
	line := dll + " x64/render.dll -> mods/render.dll"
	form := url.Values{"repo": {repo}, "tag": {tag}, "client_build": {"16042"}, "asset": {asset}, "sha256": {digest}, "files": {line}}
	post := func(b *browser, target string, form url.Values, status int) {
		t.Helper()
		form.Del("csrf")
		if r, body := b.post(target, form); r.StatusCode != status {
			t.Fatalf("%s got %d want %d %.150s", target, r.StatusCode, status, body)
		}
	}
	post(staff, path, form, 422)
	if err := a.store.SetComponent(ctx, p.ID, &catalog.ComponentRules{Windows: true}); err != nil {
		t.Fatal(err)
	}
	if _, body := owner.get("/p/render/edit"); strings.Contains(body, path) {
		t.Fatal("owner offered staff import")
	}
	if _, body := staff.get("/p/render/edit"); !strings.Contains(body, path) {
		t.Fatal("staff cannot find import")
	}
	post(owner, path, form, 403)
	release.Prerelease = true
	post(staff, path, form, 422)
	release.Prerelease = false
	release.Assets[0].DownloadURL = "https://example.org/file"
	post(staff, path, form, 422)
	release.Assets[0].DownloadURL = download
	form.Set("sha256", dll)
	post(staff, path, form, 422)
	form.Set("sha256", digest)
	data = bytes.Clone(original)
	data[0] ^= 1
	post(staff, path, form, 422)
	data = original
	form.Set("files", strings.Replace(line, dll, digest, 1))
	post(staff, path, form, 422)
	form.Set("files", line)
	post(staff, path, form, 303)
	post(staff, path, form, 409)
	v, _ := catalog.ParseVersion("1.0.1")
	r, err := a.store.Release(ctx, p.ID, v)
	if err != nil || r.State != catalog.ReleaseHeld || len(r.Signature) != 0 || r.Upstream == nil || r.Upstream.AssetID != 23 || r.Upstream.ArchiveSHA256 != digest || len(r.Files) != 1 || r.Files[0].Name != "mods/render.dll" || r.Files[0].SHA256 != dll {
		t.Fatalf("held %+v %v", r, err)
	}
	post(owner, "/p/render/components", url.Values{"setting": {"component"}}, 422)
	_, queue := staff.get("/staff/queue")
	for _, want := range []string{dll, digest, "example/render", "x64/render.dll", "mods/render.dll", "Upstream publisher"} {
		if !strings.Contains(queue, want) {
			t.Errorf("missing %s", want)
		}
	}
	if _, body := staff.get("/p/render/v/1.0.1"); !strings.Contains(body, digest) || strings.Contains(body, "DRED built it") {
		t.Error("incorrect origin on release page")
	}
	approve := fmt.Sprintf("/staff/queue/%d", r.ID)
	a.srvr.SetSigner(nil)
	post(staff, approve, url.Values{"action": {"approve"}}, 503)
	a.srvr.SetSigner(signer)
	post(staff, approve, url.Values{"action": {"approve"}}, 303)
	r, err = a.store.Release(ctx, p.ID, v)
	if err != nil || r.State != catalog.ReleasePublished {
		t.Fatalf("approval %v %v", r.State, err)
	}
	if err := signing.Verify(pub, signing.Signed{Record: signing.Record{Project: p.ID, Version: v.String(), Channel: "release", SHA256: r.FileSHA256, PublishedAt: r.PublishedAt}, Signature: r.Signature}); err != nil {
		t.Fatal(err)
	}
	var api apiRelease
	apiGet(t, player, "/api/v1/projects/render/releases/1.0.1", 200, &api)
	if api.Upstream == nil || api.Upstream.Repository != "example/render" || api.Build != nil || api.Signed == nil {
		t.Fatalf("bad provenance %+v", api)
	}
	post(owner, "/p/render/components", url.Values{"setting": {"component"}}, 422)
	if resp, _ := player.get("/p/render"); resp.StatusCode != 404 {
		t.Fatal("published a standalone listing")
	}
}
