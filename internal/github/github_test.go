package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseRepo(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
	}{
		{"https://github.com/kaihanga/field-kit", "kaihanga/field-kit"},
		{"https://github.com/kaihanga/field-kit.git", "kaihanga/field-kit"},
		{"https://github.com/kaihanga/field-kit/", "kaihanga/field-kit"},
		{" https://www.github.com/A_b/c.d ", "A_b/c.d"},
		{"http://github.com/a/b", ""},
		{"https://gitlab.com/a/b", ""},
		{"https://github.com/a", ""},
		{"https://github.com/a/b/releases", ""},
		{"https://github.com/a/b?tab=x", ""},
		{"https://user@github.com/a/b", ""},
		{"https://github.com/a/..", ""},
		{"github.com/a/b", ""},
	} {
		r, err := ParseRepo(tt.in)
		if (err == nil) != (tt.want != "") || (err == nil && r.String() != tt.want) {
			t.Errorf("ParseRepo(%q) = %v, %v; want %q", tt.in, r, err, tt.want)
		}
	}
}

func TestVersionFromTag(t *testing.T) {
	for in, want := range map[string]string{"v1.2.3": "1.2.3", "1.2.3": "1.2.3", "V2.0.0": "2.0.0", "v": "v", "version-1": "version-1"} {
		if got := VersionFromTag(in); got != want {
			t.Errorf("VersionFromTag(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReleasesAndDownload(t *testing.T) {
	var srv *httptest.Server
	var sawToken string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/kai/kit/releases":
			sawToken = r.Header.Get("Authorization")
			fmt.Fprintf(w, `[
			 {"id": 3, "tag_name": "v1.3.0", "draft": true, "assets": []},
			 {"id": 2, "tag_name": "v1.2.0", "name": "Kit 1.2", "body": "Fixes.", "html_url": "https://github.com/kai/kit/releases/tag/v1.2.0",
			  "prerelease": true, "published_at": "2026-12-01T10:00:00Z",
			  "assets": [{"id": 7, "name": "Kit-1.2.0.zip", "size": 5, "browser_download_url": "%[1]s/dl/7"},
			             {"id": 8, "name": "notes.txt", "size": 3, "browser_download_url": "%[1]s/dl/8"}]}]`, srv.URL)
		case "/repos/kai/gone/releases":
			http.NotFound(w, r)
		case "/repos/kai/busy/releases":
			w.WriteHeader(http.StatusForbidden)
		case "/dl/7":
			w.Write([]byte("hello"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := &Client{API: srv.URL, Token: "tok"}

	rels, err := c.Releases(ctx, Repo{"kai", "kit"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 1 || rels[0].Tag != "v1.2.0" || !rels[0].Prerelease || rels[0].PublishedAt.Year() != 2026 || len(rels[0].Zips()) != 1 {
		t.Fatalf("releases: %+v (the draft must be left out)", rels)
	}
	if sawToken != "Bearer tok" {
		t.Fatalf("token not sent: %q", sawToken)
	}
	if _, err := c.Releases(ctx, Repo{"kai", "gone"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing repo: %v", err)
	}
	if _, err := c.Releases(ctx, Repo{"kai", "busy"}); err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("rate limit: %v", err)
	}

	zip := rels[0].Zips()[0]
	if data, err := c.Download(ctx, zip, 10); err != nil || string(data) != "hello" {
		t.Fatalf("download: %q, %v", data, err)
	}
	if _, err := c.Download(ctx, zip, 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit by its listed size: %v", err)
	}
	lying := zip
	lying.Size = 1
	if _, err := c.Download(ctx, lying, 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit while reading: %v", err)
	}
	if _, err := c.Download(ctx, Asset{DownloadURL: "http://elsewhere.example/x"}, 10); err == nil {
		t.Fatal("a plain-http asset elsewhere was fetched")
	}
}

func TestBuildNotes(t *testing.T) {
	commit := strings.Repeat("a", 40)
	const notes = `{"tag_name":"v1.2.3","target_commitish":"main","body":"Changes"}`
	for _, tt := range []struct {
		name, release, sha, want string
		status                   int
		fail                     bool
	}{
		{"exact", notes, commit + "\n", "Changes", 200, false},
		{"moved tag", notes, strings.Repeat("b", 40), "", 200, true},
		{"short commit", notes, commit[:8], "", 200, true},
		{"unresolved tag", notes, "missing", "", 200, true},
		{"different tag", `{"tag_name":"v9.9.9","body":"Other"}`, "", "", 200, false},
		{"draft", `{"draft":true,"tag_name":"v1.2.3","body":"Secret"}`, "", "", 200, false},
		{"blank", `{"tag_name":"v1.2.3","body":" "}`, "", "", 200, false},
		{"no release", "", "", "", 404, false},
		{"unavailable", "", "", "", 503, true},
		{"bad JSON", "{", "", "", 200, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/owner/mod/releases/tags/v1.2.3":
					w.WriteHeader(tt.status)
					fmt.Fprint(w, tt.release)
				case "/repos/owner/mod/commits/refs/tags/v1.2.3":
					if tt.sha == "" || r.Header.Get("Accept") != "application/vnd.github.sha" {
						t.Error("unexpected commit lookup")
					}
					if tt.sha == "missing" {
						w.WriteHeader(404)
					}
					fmt.Fprint(w, tt.sha)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			c := Client{API: server.URL}
			got, err := c.BuildNotes(context.Background(), Repo{"owner", "mod"}, "v1.2.3", commit)
			if got != tt.want || (err != nil) != tt.fail {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}
