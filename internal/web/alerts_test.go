package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dred/internal/catalog"
	"dred/internal/config"
)

func TestModerationAlerts(t *testing.T) {
	ctx := context.Background()
	messages := make(chan string, 20)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Content string
			Allowed struct{ Parse []string } `json:"allowed_mentions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil || m.Allowed.Parse == nil || len(m.Allowed.Parse) > 0 || r.URL.Query().Get("wait") != "true" || r.URL.Path != "/private" || r.Method != "POST" {
			t.Errorf("invalid private post: %v %v", m, err)
		}
		messages <- m.Content
		if len(messages) == 1 && (strings.Contains(m.Content, "first release") || strings.Contains(m.Content, "**Approved**")) {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer hook.Close()
	a := newApp(t, func(c *config.Config) {
		c.Announce.DiscordWebhook = hook.URL + "/public"
		c.Announce.ModerationWebhook = hook.URL + "/private"
	})
	staff := a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")
	u, err := a.store.UserByIdentity(ctx, "stub", "staff-1")
	if err != nil {
		t.Fatal(err)
	}
	ver, _ := catalog.ParseVersion("1.0.0")
	rel, err := a.store.CreateRelease(ctx, catalog.Release{ProjectID: "bezgelor-field-kit", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: "aa", FileName: "a.zip", State: catalog.ReleaseHeld, HoldReason: "first release", UploadedBy: u.ID, CreatedAt: a.now()})
	if err != nil {
		t.Fatal(err)
	}
	badge := `class="queue-count"`
	if _, body := staff.get("/"); !strings.Contains(body, badge) || !strings.Contains(body, `>1</span>`) {
		t.Error("staff missing count")
	}
	if _, body := a.browser().get("/"); strings.Contains(body, badge) {
		t.Error("public badge")
	}
	poll := func() { a.srvr.sendModerationAlerts(ctx) }
	poll()
	poll()
	poll()
	if len(messages) != 2 {
		t.Fatalf("want failure and one retry, got %d", len(messages))
	}
	<-messages
	msg := <-messages
	for _, part := range []string{"Bezgelor Field Kit", "1.0.0", "first release", "/staff/queue", fmt.Sprintf("#held-%d", rel.ID)} {
		if !strings.Contains(msg, part) {
			t.Errorf("missing %s in %s", part, msg)
		}
	}
	// The next process must use the same delivery state after a restart.
	restarted := &Server{cfg: a.srvr.cfg, store: a.store, now: a.now, log: a.srvr.log, hookClient: a.srvr.hookClient}
	restarted.sendModerationAlerts(ctx)
	if len(messages) != 0 {
		t.Error("replayed alert on restart")
	}
	a.skew.Add(int64(24*time.Hour + time.Minute))
	poll()
	poll()
	if len(messages) != 1 || !strings.Contains(<-messages, "reminder") {
		t.Fatal("expected one daily reminder")
	}
	if err := a.store.ApproveRelease(ctx, rel.ID, a.now(), "", nil); err != nil {
		t.Fatal(err)
	}
	// A failed approval notice survives a restart. A successful one stays delivered.
	poll()
	restarted.sendModerationAlerts(ctx)
	poll()
	want := "**Approved** · Bezgelor Field Kit 1.0.0\nRelease <" + a.srv.URL + "/p/bezgelor-field-kit/v/1.0.0>"
	if len(messages) != 2 || <-messages != want || <-messages != want {
		t.Fatal("want one approval followed by one retry, both with the release link")
	}
	a.skew.Add(int64(25 * time.Hour))
	poll()
	if len(messages) != 0 {
		t.Error("reminder after approval")
	}
	if _, body := staff.get("/"); strings.Contains(body, badge) {
		t.Error("badge after approval")
	}
	b, err := a.store.CreateBuild(ctx, catalog.Build{ProjectID: rel.ProjectID, Tag: "v1.1.0", Version: "1.1.0", CreatedAt: a.now(), State: catalog.BuildFailed, Message: "the runner did not start the build"}, "unused")
	if err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	if len(messages) != 1 {
		t.Fatal("expected one failure alert")
	}
	if msg := <-messages; !strings.Contains(msg, "runner did not start") || strings.Contains(msg, "Build log") {
		t.Fatal("missing or duplicate failure alert")
	}
	b.State = catalog.BuildQueued
	b.CreatedAt = a.now().Add(time.Minute)
	if _, err := a.store.RestartBuild(ctx, b, "retry"); err != nil {
		t.Fatal(err)
	}
	poll()
	a.skew.Add(int64(buildTTL + 2*time.Minute))
	poll()
	poll()
	if len(messages) != 1 || !strings.Contains(<-messages, "timed out") {
		t.Fatal("expected one timeout for new attempt")
	}

	sum, _, err := a.blobs.Put(strings.NewReader("private output"), ".log")
	if err != nil {
		t.Fatal(err)
	}
	// A failure with a recorded log links to it without copying any output.
	b.Tag, b.Version, b.State, b.CreatedAt = "v1.2.0", "1.2.0", catalog.BuildQueued, a.now()
	n, err := a.store.CreateBuild(ctx, b, "next")
	if err != nil {
		t.Fatal(err)
	}
	n.State, n.LogSHA256 = catalog.BuildFailed, sum
	if err := a.store.UpdateBuild(ctx, n); err != nil {
		t.Fatal(err)
	}
	poll()
	if len(messages) != 1 {
		t.Fatal("missing alert with log")
	}
	if msg := <-messages; !strings.Contains(msg, fmt.Sprintf("Build log <%s/p/%s/builds/%d/log>", a.srv.URL, n.ProjectID, n.ID)) || strings.Contains(msg, "private output") {
		t.Error("expected only a private log link")
	}
}
