package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/signing"
)

type waitingSigner struct {
	signing.Signer
	entered chan struct{}
	finish  chan struct{}
}

func (s *waitingSigner) Sign(ctx context.Context, _ signing.Record) (signing.Signed, error) {
	s.entered <- struct{}{}
	select {
	case <-ctx.Done():
		return signing.Signed{}, ctx.Err()
	case <-s.finish:
		if err := ctx.Err(); err != nil {
			return signing.Signed{}, err
		}
		return signing.Signed{KeyID: "test", Signature: []byte("signed")}, nil
	}
}

func TestOverlappingDecisionsSurviveNavigation(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.OpenUploads = true })
	owner, staff := a.browser(), a.browser()
	owner.signIn("stub", a.stub, "player-7")
	owner.enrol("player-7")
	staff.signInStaff()
	createFieldKit(t, owner, "listed")
	const id = "bezgelor-field-kit"
	for _, v := range []string{"1.1.0", "1.2.0"} {
		if r, b := owner.upload(id, fieldKitZip(t, v, "release"), map[string]string{"terms": "on"}); r.StatusCode != 303 {
			t.Fatalf("upload %d %s", r.StatusCode, b)
		}
	}
	held, n, err := a.store.ReleasesInState(t.Context(), catalog.ReleaseHeld, 10, 0)
	if err != nil || n != 2 {
		t.Fatalf("held %d: %v", n, err)
	}
	sign := &waitingSigner{entered: make(chan struct{}, 2), finish: make(chan struct{})}
	a.srvr.signer = sign
	done := make(chan int, 2)
	u, _ := url.Parse(a.srv.URL)
	handler := a.srvr.Handler()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, rel := range held {
		f := url.Values{"csrf": {staff.csrf()}, "inline": {"1"}, "action": {"approve"}}
		req := httptest.NewRequestWithContext(ctx, "POST", "/staff/queue/"+itoa(rel.ID), strings.NewReader(f.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, cookie := range staff.jar.Cookies(u) {
			req.AddCookie(cookie)
		}
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			done <- w.Code
		}()
	}
	for range held {
		select {
		case <-sign.entered:
		case code := <-done:
			t.Fatalf("returned before signing: %d", code)
		case <-time.After(5 * time.Second):
			close(sign.finish)
			t.Fatal("decisions did not reach signing together")
		}
	}
	cancel() // both browser requests disappear as the moderator leaves the page
	close(sign.finish)
	for range held {
		if code := <-done; code != http.StatusNoContent {
			t.Errorf("decision: %d", code)
		}
	}
	for _, rel := range held {
		got, err := a.store.Release(t.Context(), id, rel.Version)
		if err != nil || got.State != catalog.ReleasePublished || got.KeyID != "test" {
			t.Errorf("%s after navigation: %s, %v", rel.Version, got.State, err)
		}
	}
}

func TestLuaSubmissionChecks(t *testing.T) {
	if _, err := exec.LookPath("luac5.1"); err != nil {
		t.Skip("requires luac5.1")
	}
	a := newApp(t, func(c *config.Config) {
		c.OpenUploads = true
		c.CheckLua = true
		c.ScanCommand = []string{"sh", "-c", "cat >/dev/null"}
	})
	owner, staff := a.browser(), a.browser()
	owner.signIn("stub", a.stub, "player-7")
	owner.enrol("player-7")
	staff.signInStaff()
	createFieldKit(t, owner, "listed")
	const id = "bezgelor-field-kit"
	bundle := func(lua string) []byte {
		return addonZip(t, zipEntry{"BezgelorFieldKit/toc.xml", `<Addon Name="BezgelorFieldKit" Version="1.0.0" APIVersion="16"/>`},
			zipEntry{"BezgelorFieldKit/first.lua", "error('must not run')"},
			zipEntry{"BezgelorFieldKit/Lib/second.LUA", lua})
	}
	data := bundle("local x = 1\nif x then\n return x")
	resp, body := owner.upload(id, data, map[string]string{"terms": "on"})
	if resp.StatusCode != 422 || !strings.Contains(body, "BezgelorFieldKit/Lib/second.LUA: line 3") || !strings.Contains(body, "Close the indicated block with end") {
		t.Fatalf("syntax error %d: %s", resp.StatusCode, body)
	}
	// Source builds, GitHub imports and the token API use the same non-form entry point.
	p, err := a.store.Project(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, refusal, err := a.srvr.publish(t.Context(), p, owner.viewer().User.ID, "test", publishInput{Data: data}); err != nil || refusal == nil || refusal.Status != 422 || !strings.Contains(refusal.Msg, "line 3") {
		t.Fatalf("import: %+v, %v", refusal, err)
	}
	if releases, err := a.store.Releases(t.Context(), id, false); err != nil || len(releases) != 0 {
		t.Fatalf("bad version was reserved: %v, %v", releases, err)
	}
	if r, b := owner.upload(id, bundle("\xef\xbb\xbfreturn TradeLib"), nil); r.StatusCode != 303 {
		t.Fatalf("corrected upload: %d %s", r.StatusCode, b)
	}
	a.srvr.scanPending(t.Context())
	_, body = staff.get("/staff/queue")
	for _, want := range []string{"Known executable headers", "Addon manifests", "Lua 5.1 syntax", "Lua review flags", "Virus scan", `class="review-preview"`, "review flags: trade"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	held, n, err := a.store.ReleasesInState(t.Context(), catalog.ReleaseHeld, 10, 0)
	if err != nil || n != 1 || held[0].Checks != catalog.CheckedAddon|catalog.CheckedLua|catalog.ScanClean|catalog.LuaReviewFlag {
		t.Fatalf("submission evidence: %+v, %v", held, err)
	}
}

func TestReviewChecks(t *testing.T) {
	for _, tc := range []struct {
		checks catalog.UploadChecks
		virus  string
	}{
		{0, "Not recorded"}, {catalog.CheckedNative | catalog.ScanUnavailable, "Unavailable"}, {catalog.CheckedRecipe | catalog.ScanDisabled, "Not run"}, {catalog.CheckedAddon | catalog.ScanClean, "Passed"},
	} {
		rows := reviewChecks(tc.checks)
		if rows[len(rows)-1] != (reviewCheck{"Virus scan", tc.virus}) {
			t.Errorf("unexpected scan: %v", rows)
		}
		for _, row := range rows {
			if tc.checks&catalog.CheckedAddon == 0 && (strings.Contains(row.Name, "executable") || strings.Contains(row.Name, "Lua")) {
				t.Errorf("addon checks on other kind: %v", rows)
			}
			if row.Name == "Lua 5.1 syntax" && row.Status == "Passed" {
				t.Error("gave credit for a skipped Lua check")
			}
		}
	}
}
