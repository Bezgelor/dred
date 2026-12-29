package web

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/config"
)

func TestConfirmPrerelease(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	b.signInStaff()
	const id = "bezgelor-field-kit"
	createFieldKit(t, b, "listed")
	for _, tt := range []struct{ version, suffix, expected, channel string }{
		{"1.1.25", "_Beta", "1.1.25_Beta", "beta"},
		{"1.1.26", "-ALPHA", "1.1.26", "alpha"},
		{"1.1.27", "_alpha", "", "alpha"},
		{"1.1.28", "-beta", "1.1.28_BETA", "beta"},
	} {
		t.Run(tt.suffix, func(t *testing.T) {
			raw := tt.version + tt.suffix
			data := fieldKitZip(t, raw, tt.channel)
			if tt.expected == "" {
				data = addonZip(t, zipEntry{"Kit/toc.xml", `<Addon Name="Kit" Version="` + raw + `" APIVersion="16"/>`})
			}
			sum := fmt.Sprintf("%x", sha256.Sum256(data))
			fields := map[string]string{"channel": "release", "version": tt.expected, "changelog": "Testing."}
			resp, body := b.upload(id, data, fields)
			if resp.StatusCode != 200 || !strings.Contains(body, "Publish "+tt.channel) || !strings.Contains(body, `name="confirm" value="`+sum+`"`) || !strings.Contains(body, "Testing.") {
				t.Fatalf("no confirmation for %s (%d)", raw, resp.StatusCode)
			}
			v, _ := catalog.ParseVersion(tt.version)
			fields["confirm"] = sum
			if resp, _ := b.upload(id, data, fields); resp.StatusCode != 422 {
				t.Fatalf("stable confirmation: %d", resp.StatusCode)
			}
			fields["channel"] = tt.channel
			if resp, _ := b.upload(id, fieldKitZip(t, tt.version, tt.channel), fields); resp.StatusCode != 422 {
				t.Fatalf("changed file: %d", resp.StatusCode)
			}
			if _, err := a.store.Release(t.Context(), id, v); !errors.Is(err, catalog.ErrNotFound) {
				t.Fatal("published before confirmation", err)
			}
			if resp, _ := b.upload(id, data, fields); resp.StatusCode != 303 {
				t.Fatalf("confirmation: %d", resp.StatusCode)
			}
			rel, err := a.store.Release(t.Context(), id, v)
			if err != nil || string(rel.Channel) != tt.channel || rel.FileSHA256 != sum || rel.Changelog != "Testing." {
				t.Fatalf("wrong release %+v, %v", rel, err)
			}
		})
	}
	for _, tt := range []struct{ version, channel, expected string }{
		{"2.0.0_beta", "release", ""}, {"2.0.0-alpha", "beta", ""}, {"2.0.0-beta", "beta", "2.0.0-alpha"}, {"2.0.0-rc", "beta", ""}, {"2.0.0_beta.2", "beta", ""},
	} {
		if resp, _ := b.upload(id, fieldKitZip(t, tt.version, tt.channel), map[string]string{"version": tt.expected}); resp.StatusCode != 422 {
			t.Errorf("%+v accepted: %d", tt, resp.StatusCode)
		}
	}
}

func TestApprovalWhileOwnerEditing(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	owner, staff := a.browser(), a.browser()
	owner.signIn("stub", a.stub, "player-7")
	owner.enrol("player-7")
	staff.signInStaff()
	const id = "bezgelor-field-kit"
	createFieldKit(t, owner, "listed")
	if resp, _ := owner.upload(id, fieldKitZip(t, "1.3.0", "release"), map[string]string{"terms": "on"}); resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	v, _ := catalog.ParseVersion("1.3.0")
	rel, err := a.store.Release(t.Context(), id, v)
	if err != nil || rel.State != catalog.ReleaseHeld {
		t.Fatal(err, rel.State)
	}
	_, body := owner.get("/p/" + id + "/edit")
	if !strings.Contains(body, `name="original_state" value="draft"`) {
		t.Error("missing original visibility")
	}
	resp, _ := staff.post("/staff/queue/"+itoa(rel.ID), url.Values{"action": {"approve"}, "inline": {"1"}})
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("inline approval status %d", resp.StatusCode)
	}
	edit := url.Values{"name": {"Bezgelor Field Kit"}, "license": {"AGPL-3.0-only"}, "state": {"draft"}, "original_state": {"draft"}, "source_url": {"https://example.org/updated"}}
	if resp, _ := owner.post("/p/"+id+"/edit", edit); resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	p, err := a.store.Project(t.Context(), id)
	if err != nil || p.State != catalog.StateListed || p.SourceURL != edit.Get("source_url") {
		t.Errorf("stale edit %v %s %v", p.State, p.SourceURL, err)
	}
	edit.Set("original_state", "listed")
	if resp, _ := owner.post("/p/"+id+"/edit", edit); resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	if p, _ := a.store.Project(t.Context(), id); p.State != catalog.StateDraft {
		t.Error("explicit unlisting failed")
	}
}

func TestOverviewMarkdown(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	b.signInStaff()
	desc := "# fLex Fashion\n\n## New\n\n* **Outfits**\n* [Guide](https://example.org/help)\n\n![tracking](https://example.org/pixel) [bad](javascript:alert(1))\n\n<script>alert(1)</script>\n\n<img src=x onerror=alert(2)>"
	resp, _ := b.post("/projects", url.Values{"id": {"fashion"}, "kind": {"addon"}, "name": {"Fashion"}, "license": {"MIT"}, "state": {"listed"}, "description": {desc}})
	if resp.StatusCode != 303 {
		t.Fatal(resp.StatusCode)
	}
	_, body := b.get("/p/fashion")
	for _, s := range []string{"<h3>fLex Fashion</h3>", "<h4>New</h4>", "<li><strong>Outfits</strong>", "href=\"https://example.org/help\""} {
		if !strings.Contains(body, s) {
			t.Errorf("missing %s", s)
		}
	}
	for _, s := range []string{"<script>alert", "<img src=x", "javascript:", "example.org/pixel"} {
		if strings.Contains(body, s) {
			t.Errorf("unsafe output %s", s)
		}
	}
}

func TestReleaseMarkdown(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	b.signInStaff()
	const id = "bezgelor-field-kit"
	createFieldKit(t, b, "listed")
	for _, tt := range []struct {
		version, notes string
		want           []string
	}{
		{"1.1.1", "- **Before Journey:** history\n- Type `/journey`\n\n[Guide](https://example.org/help)",
			[]string{"<ul>", "<strong>Before Journey:</strong>", "<code>/journey</code>", `href="https://example.org/help"`}},
		{"1.1.2", "![caption](https://example.org/pixel) [bad](javascript:alert(1))\n\n<script>alert(1)</script>",
			[]string{"caption", "bad"}},
		{"1.1.3", "", []string{"No changelog given."}},
	} {
		t.Run(tt.version, func(t *testing.T) {
			resp, _ := b.upload(id, fieldKitZip(t, tt.version, "release"), map[string]string{"changelog": tt.notes})
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatal(resp.StatusCode)
			}
			resp, body := b.get("/p/" + id + "/v/" + tt.version)
			if resp.StatusCode != http.StatusOK {
				t.Fatal(resp.StatusCode)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q", want)
				}
			}
			for _, bad := range []string{"<script>alert", "javascript:", "example.org/pixel", "0001-01-01"} {
				if strings.Contains(body, bad) {
					t.Errorf("unexpected %q", bad)
				}
			}
		})
	}
}
