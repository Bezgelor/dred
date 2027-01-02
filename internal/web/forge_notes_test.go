package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"dred/internal/addonzip"
	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/forge"
)

func TestForgeAddonNotes(t *testing.T) {
	const release = `{"tag_name":"v1.2.3","body":"From release"}`
	const file = "# Changelog\n## [1.2.3] - 2027-01-01\nFrom file\n## 1.2.2\nOld notes"
	for _, tc := range []struct {
		name, release, commit, message, file, want string
	}{
		{"release first", release, "built", "From tag", file, "From release"},
		{"draft stays private", `{"tag_name":"v1.2.3","draft":true,"body":"Draft"}`, "built", "From tag", file, "From tag"},
		{"other release", `{"tag_name":"v1.2.30","body":"Wrong"}`, "built", "From tag", file, "From tag"},
		{"tag only", "", "built", "From tag\n-----BEGIN SSH SIGNATURE-----\nopaque", file, "From tag"},
		{"no useful tag", "", "built", "Release v1.2.3\n-----BEGIN PGP SIGNATURE-----\nopaque", file, "From file"},
		{"lightweight tag", "", "built", "", file, "From file"},
		{"moved tag", release, "elsewhere", "Wrong", file, "From file"},
		{"deleted tag", release, "", "", file, "From file"},
		{"missing notes", "", "", "", "", ""},
		{"bad response", "{", "built", "From tag", file, "From tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const repo = "/api/v1/repos/projects/kit/"
			fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.RequestURI() {
				case repo + "releases/tags/v1.2.3":
					if tc.release != "" {
						fmt.Fprint(w, tc.release)
						return
					}
				case repo + "tags/v1.2.3":
					if tc.commit != "" {
						id := "annotated"
						if tc.message == "" {
							id = tc.commit
						}
						fmt.Fprintf(w, `{"name":"v1.2.3","id":%q,"commit":{"sha":%q,"message":"Never publish commit text"}}`, id, tc.commit)
						return
					}
				case repo + "git/tags/annotated":
					json.NewEncoder(w).Encode(map[string]string{"message": tc.message})
					return
				case repo + "raw/CHANGELOG.md?ref=built":
					if tc.want != "From file" && tc.want != "" {
						t.Error("unnecessary file request")
					}
					if tc.file != "" {
						fmt.Fprint(w, tc.file)
						return
					}
				default:
					t.Errorf("unexpected request %q", r.URL.RequestURI())
				}
				http.NotFound(w, r)
			}))
			defer fs.Close()
			s := &Server{cfg: config.Config{Forge: config.Forge{Org: "projects", UnsignedTags: true}}, forge: &forge.Client{URL: fs.URL, Org: "projects"}}
			p := catalog.Project{ID: "kit", Kind: catalog.KindAddon, ForgeRepo: "projects/kit"}
			b := catalog.Build{Tag: "v1.2.3", Version: "1.2.3", CommitSHA: "built"}
			if got := s.forgeAddonNotes(httptest.NewRequest("POST", "/", nil), p, b); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVersionSection(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"# Changelog\n## Unreleased\nLater\n## [1.2.3] - 2027-01-01\n### Fixed\n- **Crash**\n\n### New\n- Colours\n## 1.2.2\nOlder", "### Fixed\n- **Crash**\n\n### New\n- Colours"},
		{"## v1.2.30\nWrong\n## 1.2.3-rc1\nWrong\n## [1.2.3-beta]\nWrong", ""},
		{"\ufeff## [v1.2.3](https://example.org/tag)\r\nGood\r\n# Older\r\nBad", "Good"},
		{"Version 1.2.3\n-------------\nGood\n\nOld\n---\nBad", "Good"},
		{"> ## 1.2.3\n> Wrong\n\n~~~\n## v1.2.3\n~~~\n# Release v1.2.3\nGood\n~~~\n## Example\n~~~\n# End", "Good\n~~~\n## Example\n~~~"},
		{"## 1.2.3\n## 1.2.2\nOld", ""},
		{"## 1.2.3", ""},
	} {
		if got := versionSection([]byte(tc.src), "1.2.3"); got != tc.want {
			t.Errorf("%q gave %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestForgeUploadNotes(t *testing.T) {
	const toc = `<Addon Name="Kit" Version="1.2.3" APIVersion="16"/>`
	data := addonZip(t, zipEntry{"Kit/toc.xml", toc}, zipEntry{"Kit/Run.lua", "return 1"}, zipEntry{"Kit/README.md", "Help"})
	m, err := addonzip.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := fingerprint(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, dir, codeDir, code, want string }{
		{"root", "", "", "return 1", "Good"},
		{"nested with docs at root", "Kit/", "Kit/", "return 1", "Good"},
		{"mixed layouts", "Kit/", "", "return 1", ""},
		{"file differs", "Kit/", "Kit/", "return 2", ""},
		{"missing file", "Kit/", "Missing/", "return 1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var src bytes.Buffer
			gz := gzip.NewWriter(&src)
			w := tar.NewWriter(gz)
			for name, body := range map[string]string{tc.dir + "toc.xml": toc, tc.codeDir + "Run.lua": tc.code, "README.md": "Help"} {
				if err := w.WriteHeader(&tar.Header{Name: "project/" + name, Size: int64(len(body))}); err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write([]byte(body)); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/api/v1/repos/projects/kit/") {
				case "tags/v1.2.3":
					http.NotFound(w, r)
				case "tags/1.2.3":
					fmt.Fprint(w, `{"name":"1.2.3","id":"built","commit":{"sha":"built"}}`)
				case "releases/tags/1.2.3":
					fmt.Fprint(w, `{"tag_name":"1.2.3","body":"Good"}`)
				case "archive/built.tar.gz":
					w.Write(src.Bytes())
				default:
					t.Errorf("unexpected request %q", r.URL.Path)
				}
			}))
			defer fs.Close()
			s := &Server{cfg: config.Config{Forge: config.Forge{Org: "projects"}}, forge: &forge.Client{URL: fs.URL, Org: "projects"}}
			p := catalog.Project{ID: "kit", Kind: catalog.KindAddon, ForgeRepo: "projects/kit", State: catalog.StateListed}
			if got := s.uploadNotes(t.Context(), p, publishInput{}, m, files); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if got := s.uploadNotes(t.Context(), p, publishInput{Changelog: "Author"}, m, files); got != "Author" {
				t.Errorf("lost author's notes: %q", got)
			}
		})
	}
}

func TestForgeUploadChangelogFile(t *testing.T) {
	ff := &fakeForge{private: map[string]bool{}}
	fs := httptest.NewServer(ff)
	defer fs.Close()
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.Forge = config.Forge{URL: fs.URL, Token: "forge-admin", Org: "projects"}
	})
	player := a.browser()
	player.signIn("stub", a.stub, "player-7")
	player.enrol("player-7")
	if resp, _ := player.post("/account/handle", url.Values{"handle": {"maker"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("handle: %d", resp.StatusCode)
	}
	if resp, body := player.post("/projects", url.Values{"id": {"kit"}, "name": {"Kit"}, "kind": {"addon"}, "license": {"MIT"}, "state": {"draft"}, "host": {"forge"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	if resp, body := player.get("/p/kit/upload"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "CHANGELOG.md") || strings.Contains(body, "forge release description") {
		t.Fatalf("draft upload help: %d %s", resp.StatusCode, body)
	}
	data := addonZip(t, zipEntry{"Kit/toc.xml", `<Addon Name="Kit" Version="1.2.3" APIVersion="16"/>`}, zipEntry{"Kit/CHANGELOG.md", "## Unreleased\nLater\n## [1.2.3]\n- New **map**\n## 1.2.2\nOld"})
	if resp, body := player.upload("kit", data, map[string]string{"terms": "on"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", resp.StatusCode, body)
	}
	rels, err := a.store.Releases(t.Context(), "kit", false)
	if err != nil || len(rels) != 1 || rels[0].Changelog != "- New **map**" {
		t.Fatalf("release: %v %v", rels, err)
	}
}
