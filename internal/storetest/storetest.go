// Package storetest is the behaviour every catalog.Store must have, as one
// table of tests that each store's own tests run against a fresh, empty store.
package storetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"dred/internal/catalog"
)

var ctx = context.Background()

// Run runs every case, each against a new store from open.
func Run(t *testing.T, open func(t *testing.T) catalog.Store) {
	cases := []struct {
		name string
		fn   func(t *testing.T, s catalog.Store)
	}{
		{"IdentitiesAreKeyedOnProviderAndSubject", testIdentitiesAreKeyedOnProviderAndSubject},
		{"LinkUnfinishedIdentity", testLinkUnfinishedIdentity},
		{"Roles", testRoles},
		{"AddonSync", testAddonSync},
		{"SessionsAndLoginStates", testSessionsAndLoginStates},
		{"ProjectsAndReleases", testProjectsAndReleases},
		{"DraftLimit", testDraftLimit},
		{"SearchProjects", testSearchProjects},
		{"SearchClientCompatibility", testSearchClientCompatibility},
		{"ComponentOffers", testComponentOffers},
		{"AuditLog", testAuditLog},
		{"AddressRetention", testAddressRetention},
		{"LocalPasswords", testLocalPasswords},
		{"ProjectNamesAreUnique", testProjectNamesAreUnique},
		{"PendingSessions", testPendingSessions},
		{"TwoStep", testTwoStep},
		{"LinkedRepos", testLinkedRepos},
		{"Upstream", testUpstream},
		{"Archive", testArchive},
		{"DiscoveryListings", testDiscoveryListings},
		{"Moderation", testModeration},
		{"ProjectTokens", testProjectTokens},
		{"Reports", testReports},
		{"UpdateProject", testUpdateProject},
		{"BansAndOwners", testBansAndOwners},
		{"ForgeRepos", testForgeRepos},
		{"Handles", testHandles},
		{"DisplayNames", testDisplayNames},
		{"Builds", testBuilds},
		{"ScanQueue", testScanQueue},
		{"NativeBuilds", testNativeBuilds},
		{"Fingerprints", testFingerprints},
		{"Screenshots", testScreenshots},
		{"ProjectIcon", testProjectIcon},
		{"DeleteAndDependents", testDeleteAndDependents},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { c.fn(t, open(t)) })
	}
}

func testIdentitiesAreKeyedOnProviderAndSubject(t *testing.T, s catalog.Store) {
	now := time.Unix(1_800_000_000, 0)
	// Same email at two providers: two separate accounts, never merged.
	a, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "Ana", Email: "x@example.org", CreatedAt: now},
		catalog.Identity{Provider: "bezgelor", Subject: "1", Email: "x@example.org", EmailVerified: true, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "Ana", Email: "x@example.org", CreatedAt: now},
		catalog.Identity{Provider: "github", Subject: "1", Email: "x@example.org", EmailVerified: true, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Fatal("two providers with the same email were merged into one account")
	}

	tests := []struct {
		provider, subject string
		want              int64
		wantErr           error
	}{
		{"bezgelor", "1", a.ID, nil},
		{"github", "1", b.ID, nil},
		{"bezgelor", "2", 0, catalog.ErrNotFound},
		{"local", "1", 0, catalog.ErrNotFound},
	}
	for _, tt := range tests {
		u, err := s.UserByIdentity(ctx, tt.provider, tt.subject)
		if !errors.Is(err, tt.wantErr) {
			t.Errorf("%s:%s err = %v, want %v", tt.provider, tt.subject, err, tt.wantErr)
		}
		if err == nil && u.ID != tt.want {
			t.Errorf("%s:%s user %d, want %d", tt.provider, tt.subject, u.ID, tt.want)
		}
	}

	// A changed address follows on that identity and its account, and nowhere else.
	for _, step := range []struct {
		email string
		want  bool
	}{{"x@example.org", false}, {"new@example.org", true}, {"new@example.org", false}} {
		if got, err := s.UpdateIdentityEmail(ctx, "bezgelor", "1", step.email); err != nil || got != step.want {
			t.Errorf("address to %s: changed %v, %v, want %v", step.email, got, err, step.want)
		}
	}
	if _, err := s.UpdateIdentityEmail(ctx, "bezgelor", "2", "x@example.org"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("address of an unknown identity: err = %v, want ErrNotFound", err)
	}
	for id, want := range map[int64]string{a.ID: "new@example.org", b.ID: "x@example.org"} {
		u, err := s.User(ctx, id)
		ids, err2 := s.Identities(ctx, id)
		if err != nil || err2 != nil || u.Email != want || len(ids) != 1 || ids[0].Email != want || !ids[0].EmailVerified {
			t.Errorf("account %d: %q %+v (%v, %v), want %q", id, u.Email, ids, err, err2, want)
		}
	}
	// A second identity with an address of its own does not change the account's.
	if err := s.LinkIdentity(ctx, catalog.Identity{Provider: "other", Subject: "9", UserID: a.ID, Email: "second@example.org", EmailVerified: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateIdentityEmail(ctx, "other", "9", "third@example.org"); err != nil {
		t.Fatal(err)
	}
	if u, err := s.User(ctx, a.ID); err != nil || u.Email != "new@example.org" {
		t.Errorf("account's address after its second identity changed: %q %v", u.Email, err)
	}

	// The same identity cannot be created twice, nor linked to another user.
	if _, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "dup", CreatedAt: now},
		catalog.Identity{Provider: "bezgelor", Subject: "1", CreatedAt: now}); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("duplicate identity: err = %v, want ErrConflict", err)
	}
	if err := s.LinkIdentity(ctx, catalog.Identity{Provider: "github", Subject: "1", UserID: a.ID, CreatedAt: now}); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("link of a bound identity: err = %v, want ErrConflict", err)
	}
	// An explicit link of a new identity works.
	if err := s.LinkIdentity(ctx, catalog.Identity{Provider: "github", Subject: "99", UserID: a.ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	ids, err := s.Identities(ctx, a.ID)
	if err != nil || len(ids) != 3 {
		t.Fatalf("identities of a: %v, %v", ids, err)
	}
}

func testLinkUnfinishedIdentity(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_100_000, 0)
	for _, kind := range []string{"named", "banned", "role", "owner", "two-step", "handle", "terms", "second login", "unverified", "unverified address", "empty", "github"} {
		t.Run(kind, func(t *testing.T) {
			id := catalog.Identity{Provider: "bezgelor", Subject: kind, EmailVerified: true, CreatedAt: now}
			if kind == "github" || kind == "unverified address" {
				id.Provider, id.EmailVerified = "github", false
			}
			u, err := s.CreateUserWithIdentity(ctx, catalog.User{CreatedAt: now}, id)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "named":
				err = s.SetDisplayName(ctx, u.ID, "Someone")
			case "banned":
				err = s.SetBanned(ctx, u.ID, true)
			case "role":
				err = s.GrantRole(ctx, u.ID, catalog.RoleAdmin, 0)
			case "owner":
				err = s.AddProjectOwner(ctx, "secret-draft", u.ID)
			case "two-step":
				_, err = s.BeginTwoStep(ctx, u.ID, "secret", now)
			case "handle":
				err = s.SetHandle(ctx, u.ID, "someone")
			case "terms":
				err = s.AcceptTerms(ctx, u.ID, "1", now)
			case "second login":
				err = s.LinkIdentity(ctx, catalog.Identity{Provider: "other", Subject: "extra", UserID: u.ID, CreatedAt: now})
			case "unverified":
				id.EmailVerified = false
			case "unverified address":
				id.Email = "someone@example.org"
			}
			if err != nil {
				t.Fatal(err)
			}
			id.UserID = owner.ID
			old, err := s.LinkUnfinishedIdentity(ctx, id)
			want := u.ID
			if kind == "empty" || kind == "github" {
				if err != nil || old != u.ID {
					t.Fatalf("link: %d, %v", old, err)
				}
				want = owner.ID
			} else if !errors.Is(err, catalog.ErrConflict) {
				t.Fatalf("expected conflict, got %v", err)
			}
			if got, err := s.UserByIdentity(ctx, id.Provider, id.Subject); err != nil || got.ID != want || got.Banned != (kind == "banned") {
				t.Fatalf("account after link: %d, banned %v, %v", got.ID, got.Banned, err)
			}
		})
	}
}

func testRoles(t *testing.T, s catalog.Store) {
	now := time.Unix(1_800_000_000, 0)
	u, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "K", CreatedAt: now}, catalog.Identity{Provider: "local", Subject: "k", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		do   func() error
		want []catalog.Role
	}{
		{func() error { return nil }, nil},
		{func() error { return s.GrantRole(ctx, u.ID, catalog.RoleModerate, 0) }, []catalog.Role{catalog.RoleModerate}},
		{func() error { return s.GrantRole(ctx, u.ID, catalog.RoleModerate, 0) }, []catalog.Role{catalog.RoleModerate}}, // idempotent
		{func() error { return s.GrantRole(ctx, u.ID, catalog.RoleAdmin, 0) }, []catalog.Role{catalog.RoleAdmin, catalog.RoleModerate}},
		{func() error { return s.RevokeRole(ctx, u.ID, catalog.RoleModerate) }, []catalog.Role{catalog.RoleAdmin}},
		{func() error { return s.GrantRole(ctx, u.ID, "root", 0) }, []catalog.Role{catalog.RoleAdmin}},
	}
	for i, st := range steps {
		err := st.do()
		if i == len(steps)-1 {
			if err == nil {
				t.Error("granting an unknown role succeeded")
			}
		} else if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		got, err := s.Roles(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(st.want) {
			t.Fatalf("step %d: roles %v, want %v", i, got, st.want)
		}
		for j := range got {
			if got[j] != st.want[j] {
				t.Fatalf("step %d: roles %v, want %v", i, got, st.want)
			}
		}
	}
}

func testSessionsAndLoginStates(t *testing.T, s catalog.Store) {
	now := time.Unix(1_800_000_000, 0)
	u, _ := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "K", CreatedAt: now}, catalog.Identity{Provider: "local", Subject: "k", CreatedAt: now})
	if err := s.CreateSession(ctx, catalog.Session{TokenHash: "h1", UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		hash    string
		at      time.Time
		wantErr error
	}{
		{"live", "h1", now.Add(time.Minute), nil},
		{"expired", "h1", now.Add(2 * time.Hour), catalog.ErrNotFound},
		{"unknown", "h2", now, catalog.ErrNotFound},
	}
	for _, tt := range tests {
		_, err := s.Session(ctx, tt.hash, tt.at)
		if !errors.Is(err, tt.wantErr) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.wantErr)
		}
	}
	// A later sign-in takes the ended ones away, and only those.
	for i, at := range []time.Time{now.Add(30 * time.Minute), now.Add(time.Hour)} {
		if err := s.CreateSession(ctx, catalog.Session{TokenHash: fmt.Sprintf("later%d", i), UserID: u.ID, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Session(ctx, "h1", now); (err == nil) != (i == 0) {
			t.Errorf("after the sign-in at %v: the ended session gives %v", at, err)
		}
	}
	if err := s.CreateSession(ctx, catalog.Session{TokenHash: "h1", UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(ctx, "h1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, "h1", now); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("deleted session still found: %v", err)
	}

	ls := catalog.LoginState{State: "st", Provider: "stub", Nonce: "n", Verifier: "v", CreatedAt: now}
	if err := s.PutLoginState(ctx, ls); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeLoginState(ctx, "st", now.Add(time.Minute)); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("stale login state accepted: %v", err)
	}
	if err := s.PutLoginState(ctx, catalog.LoginState{State: "st2", Provider: "stub", Nonce: "n", Verifier: "v", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeLoginState(ctx, "st2", now.Add(-time.Minute))
	if err != nil || got.Nonce != "n" || got.Provider != "stub" {
		t.Fatalf("take: %+v, %v", got, err)
	}
	if _, err := s.TakeLoginState(ctx, "st2", now.Add(-time.Minute)); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("login state used twice: %v", err)
	}
}

func seedCatalogue(t *testing.T, s catalog.Store) (owner catalog.User) {
	t.Helper()
	now := time.Unix(1_800_000_000, 0)
	owner, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "Kaihanga", CreatedAt: now}, catalog.Identity{Provider: "local", Subject: "kaihanga", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	projects := []catalog.Project{
		{ID: "bezgelor-field-kit", Kind: catalog.KindAddon, Name: "Bezgelor Field Kit", Author: "Bezgelor", Summary: "Testing and bug reporting", License: "AGPL-3.0-only", Categories: []string{"tools"}, State: catalog.StateListed, CreatedAt: now, UpdatedAt: now.Add(3 * time.Hour)},
		{ID: "gemini-lib", Kind: catalog.KindAddon, Name: "Gemini Lib", Summary: "A library for 100% of addons", License: "MIT", Categories: []string{"libraries"}, State: catalog.StateListed, CreatedAt: now, UpdatedAt: now.Add(time.Hour)},
		{ID: "secret-draft", Kind: catalog.KindAddon, Name: "Draft Thing", Summary: "not yet", License: "MIT", State: catalog.StateDraft, CreatedAt: now, UpdatedAt: now.Add(5 * time.Hour)},
		{ID: "old-archive", Kind: catalog.KindAddon, Name: "Old Archive", Summary: "from 2014", License: "MIT", Categories: []string{"archive"}, State: catalog.StateArchived, CreatedAt: now, UpdatedAt: now},
	}
	for _, p := range projects {
		if err := s.CreateProject(ctx, p, []int64{owner.ID}); err != nil {
			t.Fatalf("create %s: %v", p.ID, err)
		}
	}
	rel := func(project, v string, ch catalog.Channel, api []int, st catalog.ReleaseState, deps ...catalog.Dependency) {
		ver, _ := catalog.ParseVersion(v)
		if _, err := s.CreateRelease(ctx, catalog.Release{ProjectID: project, Version: ver, Channel: ch, APIVersions: api, Dependencies: deps,
			FileSHA256: "00", FileSize: 1, FileName: project + ".zip", State: st, UploadedBy: owner.ID, CreatedAt: now, PublishedAt: now}); err != nil {
			t.Fatalf("release %s %s: %v", project, v, err)
		}
	}
	rel("bezgelor-field-kit", "1.1.14", catalog.ChannelRelease, []int{16}, catalog.ReleasePublished, catalog.Dependency{ProjectID: "gemini-lib", Version: "2.3.0", Type: catalog.DepRequired})
	rel("bezgelor-field-kit", "1.2.0", catalog.ChannelBeta, []int{16}, catalog.ReleasePublished)
	rel("bezgelor-field-kit", "1.1.9", catalog.ChannelRelease, []int{16}, catalog.ReleaseWithdrawn)
	rel("gemini-lib", "2.3.0", catalog.ChannelRelease, []int{15}, catalog.ReleasePublished)
	return owner
}

func testDraftLimit(t *testing.T, s catalog.Store) {
	u := seedCatalogue(t, s)
	// Two projects with a release and two without one, including an archive.
	count := func(want int) {
		t.Helper()
		if got, err := s.UnpublishedCount(ctx, u.ID); err != nil || got != want {
			t.Fatalf("unpublished = %d, %v, want %d", got, err, want)
		}
	}
	count(2)
	create := func(id string) error {
		return s.CreateLimitedDraft(ctx, catalog.Project{ID: id, Kind: catalog.KindAddon, Name: id, License: "MIT", State: catalog.StateDraft}, u.ID, 3)
	}
	results := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		go func() { results <- create(id) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, catalog.ErrDraftLimit) {
		t.Fatalf("last slot: %v and %v", first, second)
	}
	count(3)
	v, _ := catalog.ParseVersion("1.0.0")
	now := time.Now()
	r, err := s.CreateRelease(ctx, catalog.Release{ProjectID: "secret-draft", Version: v, Channel: catalog.ChannelBeta, FileSHA256: "11", FileSize: 1, FileName: "test.zip", State: catalog.ReleaseHeld, UploadedBy: u.ID, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	count(3)
	if err := s.ApproveRelease(ctx, r.ID, now, "", nil); err != nil {
		t.Fatal(err)
	}
	count(2)
	if err := create("free-slot"); err != nil {
		t.Fatal(err)
	}
	count(3)
}

func testProjectsAndReleases(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)

	p, err := s.Project(ctx, "bezgelor-field-kit")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Bezgelor Field Kit" || p.Author != "Bezgelor" || len(p.Owners) != 1 || p.Owners[0].ID != owner.ID || len(p.Categories) != 1 {
		t.Fatalf("project: %+v", p)
	}
	if err := s.CreateProject(ctx, catalog.Project{ID: "gemini-lib", Kind: catalog.KindAddon, Name: "x", License: "MIT", State: catalog.StateListed}, nil); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("duplicate project: %v", err)
	}
	if _, err := s.Project(ctx, "nope"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("missing project: %v", err)
	}

	all, err := s.Releases(ctx, "bezgelor-field-kit", false)
	if err != nil || len(all) != 3 {
		t.Fatalf("releases: %d, %v", len(all), err)
	}
	if all[0].Version.String() != "1.2.0" || all[2].Version.String() != "1.1.9" {
		t.Errorf("releases not newest first: %v %v %v", all[0].Version, all[1].Version, all[2].Version)
	}
	pub, _ := s.Releases(ctx, "bezgelor-field-kit", true)
	if len(pub) != 2 {
		t.Errorf("published releases: %d, want 2", len(pub))
	}
	latest, err := s.LatestVersions(ctx, []string{"bezgelor-field-kit", "gemini-lib", "nope"})
	if err != nil || latest["bezgelor-field-kit"][catalog.ChannelRelease].String() != "1.1.14" || len(latest["nope"]) != 0 {
		t.Errorf("latest versions: %v %v", latest, err)
	}
	for id, byChannel := range latest {
		rs, _ := s.Releases(ctx, id, true)
		want := map[catalog.Channel]catalog.Version{}
		for _, r := range rs {
			if _, ok := want[r.Channel]; !ok {
				want[r.Channel] = r.Version
			}
		}
		if !reflect.DeepEqual(byChannel, want) {
			t.Errorf("latest versions of %s: %v, want %v", id, byChannel, want)
		}
	}
	if none, err := s.LatestVersions(ctx, nil); err != nil || len(none) != 0 {
		t.Errorf("latest versions of nothing: %v %v", none, err)
	}
	v, _ := catalog.ParseVersion("1.1.14")
	r, err := s.Release(ctx, "bezgelor-field-kit", v)
	if err != nil || len(r.Dependencies) != 1 || r.Dependencies[0].ProjectID != "gemini-lib" || len(r.APIVersions) != 1 || r.APIVersions[0] != 16 {
		t.Fatalf("release: %+v, %v", r, err)
	}
	if _, err := s.CreateRelease(ctx, r); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("duplicate version: %v", err)
	}
	deps, err := s.Dependents(ctx, "gemini-lib")
	if err != nil || len(deps) != 1 || deps[0] != "bezgelor-field-kit" {
		t.Errorf("dependents: %v, %v", deps, err)
	}

	day := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := s.CountDownload(ctx, r.ID, day); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.CountDownload(ctx, r.ID, day.Add(24*time.Hour))
	r, _ = s.Release(ctx, "bezgelor-field-kit", v)
	p, _ = s.Project(ctx, "bezgelor-field-kit")
	if r.Downloads != 4 || p.Downloads != 4 {
		t.Errorf("downloads: release %d project %d, want 4", r.Downloads, p.Downloads)
	}
}

func testSearchProjects(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	gv, _ := catalog.ParseVersion("2.3.0")
	gem, err := s.Release(ctx, "gemini-lib", gv)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.CountDownload(ctx, gem.ID, time.Unix(1_800_000_000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(ps []catalog.Project) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.ID)
		}
		return out
	}
	tests := []struct {
		name  string
		q     catalog.SearchQuery
		want  []string
		total int
	}{
		{"all public, updated first", catalog.SearchQuery{}, []string{"bezgelor-field-kit", "gemini-lib", "old-archive"}, 3},
		{"staff sees drafts", catalog.SearchQuery{IncludeHidden: true}, []string{"secret-draft", "bezgelor-field-kit", "gemini-lib", "old-archive"}, 4},
		{"text in name", catalog.SearchQuery{Text: "field"}, []string{"bezgelor-field-kit"}, 1},
		{"text in summary", catalog.SearchQuery{Text: "library"}, []string{"gemini-lib"}, 1},
		{"text in author", catalog.SearchQuery{Text: "kaihanga", Sort: catalog.SortName}, []string{"bezgelor-field-kit", "gemini-lib", "old-archive"}, 3},
		{"text in credited author", catalog.SearchQuery{Text: "bezgelor"}, []string{"bezgelor-field-kit"}, 1},
		{"text in category", catalog.SearchQuery{Text: "archive"}, []string{"old-archive"}, 1},
		{"like wildcards are literal", catalog.SearchQuery{Text: "100%"}, []string{"gemini-lib"}, 1},
		{"underscore is literal", catalog.SearchQuery{Text: "_"}, nil, 0},
		{"category", catalog.SearchQuery{Category: "libraries"}, []string{"gemini-lib"}, 1},
		{"channel beta", catalog.SearchQuery{Channel: catalog.ChannelBeta}, []string{"bezgelor-field-kit"}, 1},
		{"api 15", catalog.SearchQuery{APIVersion: 15}, []string{"gemini-lib"}, 1},
		{"api 16", catalog.SearchQuery{APIVersion: 16}, []string{"bezgelor-field-kit"}, 1},
		{"kind module", catalog.SearchQuery{Kind: catalog.KindModule}, nil, 0},
		{"by owner", catalog.SearchQuery{OwnerID: owner.ID, Sort: catalog.SortName}, []string{"bezgelor-field-kit", "gemini-lib", "old-archive"}, 3},
		{"by credited author, then the rest", catalog.SearchQuery{Sort: catalog.SortAuthor}, []string{"bezgelor-field-kit", "gemini-lib", "old-archive"}, 3},
		{"newest", catalog.SearchQuery{Sort: catalog.SortNew}, []string{"bezgelor-field-kit", "gemini-lib", "old-archive"}, 3},
		{"best match, name before author", catalog.SearchQuery{Text: "a", Sort: catalog.SortRelevance, Limit: 1}, []string{"old-archive"}, 3},
		{"best match, name's start before its middle", catalog.SearchQuery{Text: "g", Sort: catalog.SortRelevance, Limit: 2}, []string{"gemini-lib", "bezgelor-field-kit"}, 3},
		{"by credited author, in any case", catalog.SearchQuery{Author: "bezGELOR"}, []string{"bezgelor-field-kit"}, 1},
		{"part of an author is no match", catalog.SearchQuery{Author: "bezgel"}, nil, 0},
		{"sort downloads", catalog.SearchQuery{Sort: catalog.SortDownloads}, []string{"gemini-lib", "bezgelor-field-kit", "old-archive"}, 3},
		{"sort name", catalog.SearchQuery{Sort: catalog.SortName}, []string{"bezgelor-field-kit", "gemini-lib", "old-archive"}, 3},
		{"page", catalog.SearchQuery{Sort: catalog.SortName, Limit: 1, Offset: 1}, []string{"gemini-lib"}, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, total, err := s.SearchProjects(ctx, tt.q)
			if err != nil {
				t.Fatal(err)
			}
			g := ids(got)
			if len(g) != len(tt.want) || total != tt.total {
				t.Fatalf("got %v (total %d), want %v (total %d)", g, total, tt.want, tt.total)
			}
			for i := range g {
				if g[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", g, tt.want)
				}
			}
		})
	}
}

func testComponentOffers(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	const parent = "bezgelor-field-kit"
	p := catalog.Project{ID: "renderer", Name: "Renderer", Kind: catalog.KindNative, State: catalog.StateListed, License: "MIT"}
	if err := s.CreateProject(ctx, p, []int64{owner.ID}); err != nil {
		t.Fatal(err)
	}
	rules := &catalog.ComponentRules{Windows: true, Linux: true, Conflicts: []string{"alt/render.dll"}}
	if err := s.SetComponent(ctx, p.ID, rules); err != nil {
		t.Fatal(err)
	}
	choice := catalog.ComponentOffer{ID: p.ID, Enabled: true, Windows: true, Linux: true, Preselected: true}
	if err := s.SetComponentOffer(ctx, parent, choice); err != nil {
		t.Fatal(err)
	}
	expect := func(n int) {
		t.Helper()
		got, err := s.ComponentOffers(ctx, parent, false)
		if err != nil || len(got) != n {
			t.Fatalf("wanted %d components, got %+v, %v", n, got, err)
		}
		if n > 0 && (got[0].Rules.Windows != choice.Windows || got[0].Preselected != choice.Preselected || got[0].Rules.Conflicts[0] != "alt/render.dll") {
			t.Fatalf("bad settings %+v", got)
		}
	}
	expect(0)
	version, _ := catalog.ParseVersion("1.0.0")
	now := time.Now()
	rel, err := s.CreateRelease(ctx, catalog.Release{ProjectID: p.ID, Version: version, Channel: catalog.ChannelRelease, State: catalog.ReleaseHeld, FileSHA256: "00", FileName: "test.zip", FileSize: 1, CreatedAt: now, UploadedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	expect(0)
	if err := s.ApproveRelease(ctx, rel.ID, now, "key", []byte("signed")); err != nil {
		t.Fatal(err)
	}
	expect(1)
	choice.Windows, choice.Preselected = false, false
	if err := s.SetComponentOffer(ctx, parent, choice); err != nil {
		t.Fatal(err)
	}
	expect(1)
	if err := s.SetComponent(ctx, p.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetComponent(ctx, p.ID, rules); err != nil {
		t.Fatal(err)
	}
	expect(0)

	// A registered upstream component cannot become a standalone binary
	// listing, even while its first upstream release is awaiting review.
	version, _ = catalog.ParseVersion("1.1.0")
	imported := catalog.Release{ProjectID: p.ID, Version: version, Channel: catalog.ChannelRelease, State: catalog.ReleaseHeld, FileSHA256: "11", FileName: "test.zip", FileSize: 1, CreatedAt: now, UploadedBy: owner.ID,
		Checks: catalog.CheckedUpstream, Upstream: &catalog.UpstreamPackage{Repository: "example/render", AssetID: 9, Files: []catalog.NativeFile{{From: "x64/test.dll", To: "test.dll"}}}}
	if _, err := s.CreateRelease(ctx, imported); err != nil {
		t.Fatal(err)
	}
	got, err := s.Release(ctx, p.ID, version)
	if err != nil || got.Upstream == nil || got.Upstream.AssetID != 9 || len(got.Upstream.Files) != 1 || got.Upstream.Files[0].From != "x64/test.dll" || got.Checks != catalog.CheckedUpstream {
		t.Fatalf("lost import record %+v, %v", got, err)
	}
	if err := s.SetComponent(ctx, p.ID, nil); !errors.Is(err, catalog.ErrConflict) {
		t.Fatalf("unregistered imported package: %v", err)
	}
}

func testSearchClientCompatibility(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_000_000, 0)
	v, _ := catalog.ParseVersion("1.0.0")
	for _, mod := range []struct {
		id    string
		build int
		state catalog.ReleaseState
	}{
		{"wsmod", 16042, catalog.ReleasePublished},
		{"older", 16041, catalog.ReleasePublished},
		{"pending", 16042, catalog.ReleaseHeld},
		{"pulled", 16042, catalog.ReleaseWithdrawn},
	} {
		p := catalog.Project{ID: mod.id, Kind: catalog.KindNative, Name: mod.id, License: "MIT", State: catalog.StateListed, CreatedAt: now, UpdatedAt: now}
		if err := s.CreateProject(ctx, p, []int64{owner.ID}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateRelease(ctx, catalog.Release{ProjectID: mod.id, Version: v, Channel: catalog.ChannelRelease, ClientBuild: mod.build,
			FileSHA256: "00", FileSize: 1, FileName: mod.id + ".zip", State: mod.state, UploadedBy: owner.ID, CreatedAt: now, PublishedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	// The owner name matches every project. Only Field Kit and WSMod fit this client.
	q := catalog.SearchQuery{Text: "Kaihanga", APIVersion: 16, NativeBuild: 16042, Sort: catalog.SortName, Limit: 1}
	for i, want := range []string{"bezgelor-field-kit", "wsmod"} {
		q.Offset = i
		got, total, err := s.SearchProjects(ctx, q)
		if err != nil || total != 2 || len(got) != 1 || got[0].ID != want {
			t.Errorf("page %d: got %+v, total %d, err %v, want %s of 2", i+1, got, total, err, want)
		}
	}
}

func testAddressRetention(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_100_000, 0)
	const addr = "203.0.113.9"
	for i, age := range []time.Duration{90*24*time.Hour + time.Second, 90 * 24 * time.Hour, 90*24*time.Hour - time.Second} {
		at := now.Add(-age)
		if err := s.Audit(ctx, catalog.AuditEntry{At: at, Action: "upload", Addr: "token CI " + addr}); err != nil {
			t.Fatal(err)
		}
		v, _ := catalog.ParseVersion(fmt.Sprintf("3.0.%d", i))
		if _, err := s.CreateRelease(ctx, catalog.Release{ProjectID: "gemini-lib", Version: v, Channel: catalog.ChannelRelease,
			FileSHA256: "11", FileName: "g.zip", State: catalog.ReleaseHeld, UploadedBy: owner.ID, UploadAddr: addr, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, when := range []time.Time{now, now, now.Add(time.Second)} {
		if err := s.ExpireAddresses(ctx, when); err != nil {
			t.Fatal(err)
		}
		log, err := s.AuditLog(ctx, 10, 0)
		if err != nil || len(log) != 3 {
			t.Fatalf("audit log: %+v, %v", log, err)
		}
		for i, e := range log {
			v, _ := catalog.ParseVersion(fmt.Sprintf("3.0.%d", 2-i))
			r, err := s.Release(ctx, "gemini-lib", v)
			wantAudit, wantUpload := "", ""
			if i == 0 && when.Equal(now) {
				wantAudit, wantUpload = "token CI "+addr, addr
			}
			if err != nil || e.Action != "upload" || e.Addr != wantAudit || r.UploadAddr != wantUpload {
				t.Errorf("at %v for %v: audit %q, upload %q, %v", when, v, e.Addr, r.UploadAddr, err)
			}
		}
		if seen, err := s.UploadAddrSeen(ctx, owner.ID, addr); err != nil || seen != when.Equal(now) {
			t.Errorf("address seen at %v: %v, %v", when, seen, err)
		}
	}
}

func testAuditLog(t *testing.T, s catalog.Store) {
	now := time.Unix(1_800_000_000, 0)
	for i, a := range []string{"signin", "role.grant", "project.create"} {
		if err := s.Audit(ctx, catalog.AuditEntry{At: now.Add(time.Duration(i) * time.Second), ActorID: 1, Action: a, Target: "t", Addr: "127.0.0.1"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.AuditLog(ctx, 2, 0)
	if err != nil || len(got) != 2 || got[0].Action != "project.create" || got[1].Action != "role.grant" {
		t.Fatalf("audit log: %+v, %v", got, err)
	}
}

func testLocalPasswords(t *testing.T, s catalog.Store) {
	if _, err := s.LocalPassword(ctx, "k"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	for _, h := range []string{"h1", "h2"} {
		if err := s.SetLocalPassword(ctx, "k", h); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.LocalPassword(ctx, "k"); got != h {
			t.Errorf("hash %q, want %q", got, h)
		}
	}
}

func testProjectNamesAreUnique(t *testing.T, s catalog.Store) {
	seedCatalogue(t, s)
	now := time.Unix(1_800_000_000, 0)
	mk := func(id, name string) catalog.Project {
		return catalog.Project{ID: id, Kind: catalog.KindAddon, Name: name, License: "MIT", State: catalog.StateListed, CreatedAt: now, UpdatedAt: now}
	}
	tests := []struct {
		name string
		p    catalog.Project
		want error
	}{
		{"same name other case and spacing", mk("other-kit", "  bezgelor   FIELD kit"), catalog.ErrNameTaken},
		{"hidden project's name counts too", mk("other-draft", "draft thing"), catalog.ErrNameTaken},
		{"id taken", mk("gemini-lib", "Fresh Name"), catalog.ErrConflict},
		{"id and name both taken", mk("gemini-lib", "Bezgelor Field Kit"), catalog.ErrConflict},
		{"new id and name", mk("fresh", "Fresh Name"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := s.CreateProject(ctx, tt.p, nil); !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}

	avail := []struct {
		id, name         string
		idFree, nameFree bool
	}{
		{"fresh", "Fresh Name", false, false},
		{"brand-new", "Brand New", true, true},
		{"secret-draft", "Gemini LIB", false, false},
		{"", "", true, true},
	}
	for _, a := range avail {
		idFree, nameFree, err := s.ProjectAvailable(ctx, a.id, a.name)
		if err != nil || idFree != a.idFree || nameFree != a.nameFree {
			t.Errorf("ProjectAvailable(%q, %q) = %v, %v, %v; want %v, %v", a.id, a.name, idFree, nameFree, err, a.idFree, a.nameFree)
		}
	}
}

func testPendingSessions(t *testing.T, s catalog.Store) {
	now := time.Unix(1_800_000_000, 0)
	u, _ := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "K", CreatedAt: now}, catalog.Identity{Provider: "local", Subject: "k", CreatedAt: now})
	if err := s.CreateSession(ctx, catalog.Session{TokenHash: "p1", UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour), Pending: true}); err != nil {
		t.Fatal(err)
	}
	if se, err := s.Session(ctx, "p1", now); err != nil || !se.Pending {
		t.Fatalf("new pending session: %+v, %v", se, err)
	}
	if err := s.CreateSession(ctx, catalog.Session{TokenHash: "f1", UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if se, err := s.Session(ctx, "f1", now); err != nil || se.Pending {
		t.Fatalf("a full session: %+v, %v", se, err)
	}
}

func testTwoStep(t *testing.T, s catalog.Store) {
	now := time.Unix(1_800_000_000, 0)
	u, _ := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "K", CreatedAt: now}, catalog.Identity{Provider: "local", Subject: "k", CreatedAt: now})

	if _, err := s.TwoStep(ctx, u.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("before enrolment: %v", err)
	}
	if ok, err := s.UseTwoStepCode(ctx, u.ID, 5); ok || err != nil {
		t.Fatalf("a code before enrolment: %v, %v", ok, err)
	}
	if err := s.ConfirmTwoStep(ctx, u.ID, 5, nil, now); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("confirm before enrolment: %v", err)
	}

	// Enrolment keeps the first secret: a reload of the page must not change it.
	ts, err := s.BeginTwoStep(ctx, u.ID, "SECRETONE", now)
	if err != nil || ts.Secret != "SECRETONE" || ts.On() {
		t.Fatalf("begin: %+v, %v", ts, err)
	}
	if ts, _ := s.BeginTwoStep(ctx, u.ID, "SECRETTWO", now); ts.Secret != "SECRETONE" {
		t.Fatalf("second begin replaced the secret: %+v", ts)
	}
	if ok, _ := s.UseTwoStepCode(ctx, u.ID, 5); ok {
		t.Fatal("a code was accepted before 2-step was on")
	}

	if err := s.ConfirmTwoStep(ctx, u.ID, 100, []string{"h1", "h2", "h3"}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	ts, err = s.TwoStep(ctx, u.ID)
	if err != nil || !ts.On() || ts.LastStep != 100 || ts.RecoveryLeft != 3 || !ts.ConfirmedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("after confirm: %+v, %v", ts, err)
	}
	if err := s.ConfirmTwoStep(ctx, u.ID, 200, nil, now); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("confirming twice: %v", err)
	}
	if ts, _ := s.BeginTwoStep(ctx, u.ID, "SECRETTWO", now); ts.Secret != "SECRETONE" || !ts.On() {
		t.Fatalf("begin while on: %+v", ts)
	}

	for _, tt := range []struct {
		step int64
		ok   bool
	}{{100, false}, {99, false}, {101, true}, {101, false}, {103, true}, {102, false}} {
		if ok, err := s.UseTwoStepCode(ctx, u.ID, tt.step); ok != tt.ok || err != nil {
			t.Fatalf("code at step %d: %v, %v; want %v", tt.step, ok, err, tt.ok)
		}
	}

	for _, tt := range []struct {
		hash string
		ok   bool
	}{{"h2", true}, {"h2", false}, {"nope", false}} {
		if ok, err := s.UseRecoveryCode(ctx, u.ID, tt.hash); ok != tt.ok || err != nil {
			t.Fatalf("recovery %s: %v, %v; want %v", tt.hash, ok, err, tt.ok)
		}
	}
	if ts, _ := s.TwoStep(ctx, u.ID); ts.RecoveryLeft != 2 {
		t.Fatalf("recovery codes left: %d", ts.RecoveryLeft)
	}

	if err := s.DeleteTwoStep(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TwoStep(ctx, u.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if ok, _ := s.UseRecoveryCode(ctx, u.ID, "h1"); ok {
		t.Fatal("a recovery code outlived 2-step verification")
	}
}

func testLinkedRepos(t *testing.T, s catalog.Store) {
	seedCatalogue(t, s)
	if p, _ := s.Project(ctx, "bezgelor-field-kit"); p.Repo != "" {
		t.Fatalf("a new project is linked: %q", p.Repo)
	}
	if err := s.SetProjectRepo(ctx, "bezgelor-field-kit", "https://github.com/kai/kit"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Project(ctx, "bezgelor-field-kit"); p.Repo != "https://github.com/kai/kit" {
		t.Fatalf("repo: %q", p.Repo)
	}
	if err := s.SetProjectRepo(ctx, "nope", "x"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("linking a missing project: %v", err)
	}
	now := time.Unix(1_800_000_000, 0)
	v, _ := catalog.ParseVersion("3.0.0")
	if _, err := s.CreateRelease(ctx, catalog.Release{ProjectID: "bezgelor-field-kit", Version: v, Channel: catalog.ChannelRelease, FileSHA256: "ab", FileName: "x.zip",
		State: catalog.ReleasePublished, SourceURL: "https://github.com/kai/kit/releases/tag/v3.0.0", CreatedAt: now, PublishedAt: now}); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Release(ctx, "bezgelor-field-kit", v); err != nil || r.SourceURL != "https://github.com/kai/kit/releases/tag/v3.0.0" {
		t.Fatalf("release source: %+v, %v", r, err)
	}

	owner, _ := s.UserByIdentity(ctx, "local", "kaihanga")
	if _, err := s.ProjectHook(ctx, "bezgelor-field-kit"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("hook before setting one: %v", err)
	}
	for _, secret := range []string{"first", "second"} {
		if err := s.SetProjectHook(ctx, catalog.ProjectHook{ProjectID: "bezgelor-field-kit", Secret: secret, CreatedBy: owner.ID, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if h, err := s.ProjectHook(ctx, "bezgelor-field-kit"); err != nil || h.Secret != "second" || h.CreatedBy != owner.ID || !h.CreatedAt.Equal(now) {
		t.Fatalf("hook: %+v, %v", h, err)
	}
	if err := s.DeleteProjectHook(ctx, "bezgelor-field-kit"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectHook(ctx, "bezgelor-field-kit"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("hook after delete: %v", err)
	}
}

func testDiscoveryListings(t *testing.T, s catalog.Store) {
	seedCatalogue(t, s)
	now := time.Unix(1_800_000_000, 0)
	if err := s.CreateProject(ctx, catalog.Project{ID: "sharper-shadows", Kind: catalog.KindNative, Name: "Sharper Shadows", License: "MIT", State: catalog.StateListed,
		Discovery: true, ExternalURL: "https://example.org/shadows", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.Project(ctx, "sharper-shadows")
	if err != nil || !p.Discovery || p.ExternalURL != "https://example.org/shadows" || p.Kind != catalog.KindNative {
		t.Fatalf("discovery listing: %+v, %v", p, err)
	}
	for _, tt := range []struct {
		name string
		q    catalog.SearchQuery
		want bool
	}{
		{"left out by default", catalog.SearchQuery{Text: "shadows"}, false},
		{"asked for", catalog.SearchQuery{Text: "shadows", IncludeDiscovery: true}, true},
		{"the native kind asks for it", catalog.SearchQuery{Kind: catalog.KindNative}, true},
		{"staff views", catalog.SearchQuery{Text: "shadows", IncludeHidden: true}, true},
	} {
		_, n, err := s.SearchProjects(ctx, tt.q)
		if err != nil || (n == 1) != tt.want {
			t.Errorf("%s: %d found, %v", tt.name, n, err)
		}
	}
}

func testModeration(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	for id, want := range map[string]bool{"secret-draft": false, "bezgelor-field-kit": true} {
		if published, err := s.EverPublished(ctx, id); err != nil || published != want {
			t.Errorf("%s publication history: %v, %v", id, published, err)
		}
	}
	now := time.Unix(1_800_100_000, 0)
	if n, err := s.PublishedBy(ctx, owner.ID); err != nil || n != 3 {
		t.Fatalf("published by owner: %d, %v", n, err)
	}
	mk := func(v string, at time.Time) catalog.Release {
		ver, _ := catalog.ParseVersion(v)
		r, err := s.CreateRelease(ctx, catalog.Release{ProjectID: "gemini-lib", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: "11", FileSize: 1, FileName: "g.zip",
			State: catalog.ReleaseHeld, HoldReason: "a new author", UploadedBy: owner.ID, UploadAddr: "203.0.113.9", CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b := mk("2.4.0", now), mk("2.5.0", now.Add(time.Hour))
	held, total, err := s.ReleasesInState(ctx, catalog.ReleaseHeld, 10, 0)
	if err != nil || total != 2 || len(held) != 2 || held[0].ID != a.ID || held[0].HoldReason != "a new author" {
		t.Fatalf("held queue, oldest first: %+v %d %v", held, total, err)
	}
	if page, total, _ := s.ReleasesInState(ctx, catalog.ReleaseHeld, 1, 1); total != 2 || len(page) != 1 || page[0].ID != b.ID {
		t.Fatalf("second page: %+v %d", page, total)
	}
	if n, err := s.PendingReviews(ctx); err != nil || n != 2 {
		t.Fatalf("pending reviews: %d %v", n, err)
	}
	if err := s.MarkReviewAlert(ctx, a.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkReviewReminder(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if batch, err := s.ModerationAlerts(ctx, now); err != nil || len(batch.Reviews) != 1 || batch.Reviews[0].ID != b.ID || !batch.OldestAlert.Equal(now.Add(time.Hour)) {
		t.Fatalf("pending alerts: %+v %v", batch, err)
	}
	if batch, err := s.ModerationAlerts(ctx, now); err != nil || len(batch.Approvals) != 0 {
		t.Fatal("ordinary publication or a pending review generated an approval notice", err)
	}
	// A held release is not public and has not touched the project.
	if n, _ := s.PublishedBy(ctx, owner.ID); n != 3 {
		t.Errorf("held counted as published: %d", n)
	}
	later := now.Add(48 * time.Hour)
	if err := s.SetReleaseState(ctx, a.ID, catalog.ReleaseHeld, catalog.ReleasePublished, "", later); err == nil {
		t.Fatal("SetReleaseState published a release without ApproveRelease")
	}
	if err := s.ApproveRelease(ctx, a.ID, later, "key-1", []byte{0xde, 0xad, 0xbe, 0xef}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Release(ctx, "gemini-lib", a.Version)
	if err != nil || got.State != catalog.ReleasePublished || !got.PublishedAt.Equal(later.UTC().Truncate(time.Second)) || got.KeyID != "key-1" || !bytes.Equal(got.Signature, []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("approved: %+v %v", got, err)
	}
	if p, _ := s.Project(ctx, "gemini-lib"); !p.UpdatedAt.Equal(later.UTC().Truncate(time.Second)) {
		t.Errorf("project updated at %v, want %v", p.UpdatedAt, later)
	}
	if err := s.ApproveRelease(ctx, a.ID, later, "", nil); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("approving twice: %v", err)
	}
	if err := s.SetReleaseState(ctx, b.ID, catalog.ReleaseHeld, catalog.ReleaseWithdrawn, "contains a binary", later); err != nil {
		t.Fatal(err)
	}
	if batch, err := s.ModerationAlerts(ctx, later); err != nil || len(batch.Approvals) != 1 || batch.Approvals[0].ID != a.ID {
		t.Fatal("only the approved release should have a pending confirmation", err)
	}
	if err := s.MarkApprovalAlert(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if batch, err := s.ModerationAlerts(ctx, later); err != nil || len(batch.Approvals) != 0 {
		t.Fatal("replayed a delivered approval", err)
	}
	if got, _ := s.Release(ctx, "gemini-lib", b.Version); got.State != catalog.ReleaseWithdrawn || got.WithdrawnReason != "contains a binary" || !got.PublishedAt.IsZero() {
		t.Errorf("rejected: %+v", got)
	}
	// Signing again touches a published release with that file, and nothing else.
	if err := s.SetSignature(ctx, a.ID, got.FileSHA256, "key-2", []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Release(ctx, "gemini-lib", a.Version); again.KeyID != "key-2" || !bytes.Equal(again.Signature, []byte{1, 2}) || !again.PublishedAt.Equal(got.PublishedAt) {
		t.Errorf("signed again: %+v", again)
	}
	if err := s.SetSignature(ctx, a.ID, "another file", "key-3", nil); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("signing again for another file: %v", err)
	}
	if err := s.SetSignature(ctx, b.ID, got.FileSHA256, "key-3", nil); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("signing a withdrawn release: %v", err)
	}
	if n, _ := s.PublishedBy(ctx, owner.ID); n != 4 {
		t.Errorf("published by owner after approval: %d", n)
	}
	for addr, want := range map[string]bool{"203.0.113.9": true, "198.51.100.1": false} {
		if seen, err := s.UploadAddrSeen(ctx, owner.ID, addr); err != nil || seen != want {
			t.Errorf("address %s seen = %v, %v", addr, seen, err)
		}
	}
	if v, err := s.TermsAccepted(ctx, owner.ID); err != nil || v != "" {
		t.Fatalf("terms before: %q %v", v, err)
	}
	if err := s.AcceptTerms(ctx, owner.ID, "2026-12-17", now); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.TermsAccepted(ctx, owner.ID); v != "2026-12-17" {
		t.Errorf("terms after: %q", v)
	}
	if err := s.AcceptTerms(ctx, 9999, "x", now); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("terms for no one: %v", err)
	}
}

func testProjectTokens(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_200_000, 0)
	a, err := s.CreateProjectToken(ctx, catalog.ProjectToken{ProjectID: "gemini-lib", Name: "CI", CreatedBy: owner.ID, CreatedAt: now}, "hash-a")
	if err != nil || a.ID == 0 {
		t.Fatalf("create: %+v %v", a, err)
	}
	b, _ := s.CreateProjectToken(ctx, catalog.ProjectToken{ProjectID: "gemini-lib", Name: "laptop", CreatedBy: owner.ID, CreatedAt: now.Add(time.Hour)}, "hash-b")
	if _, err := s.CreateProjectToken(ctx, catalog.ProjectToken{ProjectID: "gemini-lib", Name: "dup", CreatedBy: owner.ID, CreatedAt: now}, "hash-a"); err == nil {
		t.Error("two tokens with one hash")
	}
	got, err := s.ProjectTokenByHash(ctx, "hash-a", now.Add(2*time.Hour))
	if err != nil || got.ID != a.ID || got.ProjectID != "gemini-lib" || got.CreatedBy != owner.ID {
		t.Fatalf("by hash: %+v %v", got, err)
	}
	if _, err := s.ProjectTokenByHash(ctx, "nope", now); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("unknown hash: %v", err)
	}
	list, err := s.ProjectTokens(ctx, "gemini-lib")
	if err != nil || len(list) != 2 || list[0].ID != b.ID || !list[1].LastUsedAt.Equal(now.Add(2*time.Hour).UTC().Truncate(time.Second)) || !list[1].Active() {
		t.Fatalf("list: %+v %v", list, err)
	}
	if err := s.RevokeProjectToken(ctx, "bezgelor-field-kit", a.ID, now); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("revoking on another project: %v", err)
	}
	if err := s.RevokeProjectToken(ctx, "gemini-lib", a.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeProjectToken(ctx, "gemini-lib", a.ID, now); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("revoking twice: %v", err)
	}
	if _, err := s.ProjectTokenByHash(ctx, "hash-a", now); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("revoked token still works: %v", err)
	}
	if list, _ := s.ProjectTokens(ctx, "gemini-lib"); len(list) != 2 || list[1].Active() {
		t.Errorf("revoked token not listed as revoked: %+v", list)
	}
}

func testReports(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_300_000, 0)
	a, err := s.CreateReport(ctx, catalog.Report{ProjectID: "gemini-lib", Version: "2.3.0", Kind: catalog.ReportMalware, Detail: "opens a socket", CreatedAt: now})
	if err != nil || a.ID == 0 {
		t.Fatalf("create: %+v %v", a, err)
	}
	b, _ := s.CreateReport(ctx, catalog.Report{ProjectID: "bezgelor-field-kit", Kind: catalog.ReportCopyright, Claimant: "A. Writer", Contact: "writer@example.org", Detail: "my art", ReporterID: owner.ID, CreatedAt: now.Add(time.Hour)})
	open, total, err := s.OpenReports(ctx, 10, 0)
	if err != nil || total != 2 || len(open) != 2 || open[0].ID != a.ID || open[1].Claimant != "A. Writer" || open[1].ReporterID != owner.ID || !open[0].Open() {
		t.Fatalf("open reports: %+v %d %v", open, total, err)
	}
	if page, _, _ := s.OpenReports(ctx, 1, 1); len(page) != 1 || page[0].ID != b.ID {
		t.Errorf("second page: %+v", page)
	}
	if err := s.ResolveReport(ctx, a.ID, owner.ID, "not malware: it is a chat addon", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveReport(ctx, a.ID, owner.ID, "again", now); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("closing twice: %v", err)
	}
	if open, total, _ := s.OpenReports(ctx, 10, 0); total != 1 || len(open) != 1 || open[0].ID != b.ID {
		t.Errorf("after closing one: %+v %d", open, total)
	}
	if err := s.SetProjectState(ctx, "gemini-lib", catalog.StateHidden); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Project(ctx, "gemini-lib"); p.State != catalog.StateHidden {
		t.Errorf("state %s", p.State)
	}
	if err := s.SetProjectState(ctx, "nope", catalog.StateHidden); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("hiding a missing project: %v", err)
	}
}

func testUpdateProject(t *testing.T, s catalog.Store) {
	seedCatalogue(t, s)
	p, _ := s.Project(ctx, "gemini-lib")
	before := p.UpdatedAt
	p.Name, p.Author, p.Summary, p.Description, p.License = "Gemini Library", "The Team", "Shared code", "Long text", "MIT OR Apache-2.0"
	p.SourceURL, p.Categories, p.State = "https://example.org/g", []string{"libraries", "tools"}, catalog.StateDraft
	if err := s.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := s.Project(ctx, "gemini-lib")
	if err != nil || got.Name != "Gemini Library" || got.Author != "The Team" || got.License != "MIT OR Apache-2.0" || got.State != catalog.StateDraft ||
		strings.Join(got.Categories, ",") != "libraries,tools" || got.SourceURL != "https://example.org/g" || !got.UpdatedAt.Equal(before) || got.ID != "gemini-lib" || got.Kind != catalog.KindAddon {
		t.Fatalf("updated: %+v %v", got, err)
	}
	// The new name is the one that is taken now, ignoring case and spacing; the old one is free.
	if _, nameFree, _ := s.ProjectAvailable(ctx, "", "gemini  LIBRARY"); nameFree {
		t.Error("the new name is not reserved")
	}
	if _, nameFree, _ := s.ProjectAvailable(ctx, "", "Gemini Lib"); !nameFree {
		t.Error("the old name is not released")
	}
	p.Name = "bezgelor  field kit"
	if err := s.UpdateProject(ctx, p); !errors.Is(err, catalog.ErrNameTaken) {
		t.Errorf("taking another's name: %v", err)
	}
	p.Name, p.ID = "Whatever", "nope"
	if err := s.UpdateProject(ctx, p); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("updating a missing project: %v", err)
	}
	p.ID, p.Name, p.Categories = "gemini-lib", "Gemini Library", nil
	if err := s.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Project(ctx, "gemini-lib"); len(got.Categories) != 0 {
		t.Errorf("categories not cleared: %v", got.Categories)
	}
}

func testBansAndOwners(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_400_000, 0)
	other, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "Other", CreatedAt: now}, catalog.Identity{Provider: "local", Subject: "other", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetBanned(ctx, other.ID, true); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.User(ctx, other.ID); !u.Banned {
		t.Error("not banned")
	}
	if err := s.SetBanned(ctx, other.ID, false); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.User(ctx, other.ID); u.Banned {
		t.Error("still banned")
	}
	if err := s.SetBanned(ctx, 9999, true); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("banning no one: %v", err)
	}
	if err := s.AddProjectOwner(ctx, "gemini-lib", other.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AddProjectOwner(ctx, "gemini-lib", other.ID); err != nil {
		t.Errorf("adding an owner twice: %v", err)
	}
	if p, _ := s.Project(ctx, "gemini-lib"); len(p.Owners) != 2 {
		t.Fatalf("owners: %+v", p.Owners)
	}
	if err := s.AddProjectOwner(ctx, "nope", other.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("owner of a missing project: %v", err)
	}
	if err := s.AddProjectOwner(ctx, "gemini-lib", 9999); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("a missing owner: %v", err)
	}
	if err := s.RemoveProjectOwner(ctx, "gemini-lib", owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveProjectOwner(ctx, "gemini-lib", other.ID); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("removing the last owner: %v", err)
	}
	if err := s.RemoveProjectOwner(ctx, "bezgelor-field-kit", other.ID); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("removing from a project with one owner: %v", err)
	}
}

func testForgeRepos(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_000_000, 0)
	p := catalog.Project{ID: "on-forge", Kind: catalog.KindAddon, Name: "On Forge", License: "MIT", ForgeRepo: "projects/on-forge", State: catalog.StateDraft, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateProject(ctx, p, []int64{owner.ID}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Project(ctx, "on-forge"); err != nil || got.ForgeRepo != "projects/on-forge" {
		t.Errorf("forge repo: %q %v", got.ForgeRepo, err)
	}
	if got, _ := s.Project(ctx, "gemini-lib"); got.ForgeRepo != "" {
		t.Errorf("a project not on the forge: %q", got.ForgeRepo)
	}
}

func testDisplayNames(t *testing.T, s catalog.Store) {
	now := time.Unix(1_800_000_000, 0)
	add := func(subject, name string) catalog.User {
		u, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: name, CreatedAt: now}, catalog.Identity{Provider: "stub", Subject: subject, CreatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	named, a, b := add("n", "Named One"), add("a", ""), add("b", "")
	for name, want := range map[string]bool{"named ONE": true, "Fresh": false} {
		if got, err := s.DisplayNameTaken(ctx, name); err != nil || got != want {
			t.Errorf("DisplayNameTaken(%q) = %v, %v, want %v", name, got, err, want)
		}
	}
	if err := s.SetDisplayName(ctx, a.ID, "named ONE"); !errors.Is(err, catalog.ErrNameTaken) {
		t.Errorf("a name someone has, in another case: %v", err)
	}
	if err := s.SetDisplayName(ctx, a.ID, "Fresh"); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.User(ctx, a.ID); u.DisplayName != "Fresh" {
		t.Errorf("name: %q", u.DisplayName)
	}
	if u, _ := s.User(ctx, b.ID); u.DisplayName != "" {
		t.Errorf("another account was named: %q", u.DisplayName)
	}
	if err := s.SetDisplayName(ctx, a.ID, "Again"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("a second name: %v", err)
	}
	if err := s.SetDisplayName(ctx, named.ID, "Again"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("renaming a named account: %v", err)
	}
	if err := s.SetDisplayName(ctx, 99999, "Nobody"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("no such account: %v", err)
	}
}

func testHandles(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_000_000, 0)
	other, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: "Other", CreatedAt: now}, catalog.Identity{Provider: "local", Subject: "other", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := s.User(ctx, owner.ID); u.Handle != "" {
		t.Fatalf("a handle before one was chosen: %q", u.Handle)
	}
	if _, err := s.UserByHandle(ctx, ""); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("the empty handle finds someone: %v", err)
	}
	if err := s.SetHandle(ctx, owner.ID, "kaihanga"); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.User(ctx, owner.ID); u.Handle != "kaihanga" {
		t.Errorf("handle: %q", u.Handle)
	}
	if u, err := s.UserByHandle(ctx, "kaihanga"); err != nil || u.ID != owner.ID {
		t.Errorf("by handle: %+v %v", u, err)
	}
	if err := s.SetHandle(ctx, owner.ID, "another"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("a second handle: %v", err)
	}
	if err := s.SetHandle(ctx, other.ID, "kaihanga"); !errors.Is(err, catalog.ErrNameTaken) {
		t.Errorf("a taken handle: %v", err)
	}
	if err := s.SetHandle(ctx, 99999, "nobody"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("no such account: %v", err)
	}
	ps, _, _ := s.SearchProjects(ctx, catalog.SearchQuery{Text: "field kit", Limit: 1})
	if len(ps) != 1 || len(ps[0].Owners) != 1 || ps[0].Owners[0].Handle != "kaihanga" {
		t.Errorf("owners carry their handle: %+v", ps)
	}
}

func testBuilds(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_000_000, 0).UTC()
	b, err := s.CreateBuild(ctx, catalog.Build{ProjectID: "gemini-lib", Tag: "v1.2.0", CommitSHA: "abc", Version: "1.2.0", ActorID: owner.ID, State: catalog.BuildQueued, CreatedAt: now}, "hash-1")
	if err != nil || b.ID == 0 {
		t.Fatalf("create: %+v %v", b, err)
	}
	if _, err := s.CreateBuild(ctx, catalog.Build{ProjectID: "gemini-lib", Tag: "v1.2.0", CommitSHA: "def", Version: "1.2.0", ActorID: owner.ID, State: catalog.BuildQueued, CreatedAt: now}, "hash-2"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("a second build of a tag: %v", err)
	}
	if got, err := s.BuildByToken(ctx, "hash-1"); err != nil || got.ID != b.ID || got.State != catalog.BuildQueued || !got.CreatedAt.Equal(now) {
		t.Errorf("by token: %+v %v", got, err)
	}
	for _, h := range []string{"", "hash-2"} {
		if _, err := s.BuildByToken(ctx, h); !errors.Is(err, catalog.ErrNotFound) {
			t.Errorf("by token %q: %v", h, err)
		}
	}
	// A retry from the queue is pinned to the failed build and its commit.
	if _, err := s.RestartBuild(ctx, b, "duplicate"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("restarted a queued build: %v", err)
	}
	b.State = catalog.BuildFailed
	if err := s.UpdateBuild(ctx, b); err != nil {
		t.Fatal(err)
	}
	moved := b
	moved.State, moved.CommitSHA = catalog.BuildQueued, "different"
	if _, err := s.RestartBuild(ctx, moved, "moved"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("restarted a changed tag: %v", err)
	}
	b.State = catalog.BuildQueued
	if _, err := s.RestartBuild(ctx, b, "pinned"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestartBuild(ctx, b, "duplicate"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("superseded a retry: %v", err)
	}
	again, err := s.RestartBuild(ctx, catalog.Build{ProjectID: "gemini-lib", Tag: "v1.2.0", CommitSHA: "abd", Version: "1.2.0", ActorID: owner.ID, State: catalog.BuildQueued, CreatedAt: now}, "hash-3")
	if err != nil || again.ID != b.ID || again.CommitSHA != "abd" {
		t.Fatalf("restart: %+v %v", again, err)
	}
	if _, err := s.BuildByToken(ctx, "hash-1"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("the token of a restarted build still works: %v", err)
	}
	b = again
	if err := s.SwapBuildCredential(ctx, b.ID, "hash-1", "stale", now); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatal("overwrote a retry", err)
	}
	if err := s.SwapBuildCredential(ctx, b.ID, "hash-3", "expired", now.Add(time.Minute)); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatal("authorized expired job", err)
	}
	if err := s.SwapBuildCredential(ctx, b.ID, "hash-3", "claimed", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SwapBuildCredential(ctx, b.ID, "hash-3", "twice", now); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatal("claimed twice", err)
	}
	if batch, err := s.ModerationAlerts(ctx, now.Add(time.Hour)); err != nil || len(batch.Failures) != 1 || batch.Failures[0].ID != b.ID {
		t.Fatalf("expired build: %+v %v", batch, err)
	}
	if err := s.MarkBuildAlert(ctx, b, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if batch, err := s.ModerationAlerts(ctx, now.Add(time.Hour)); err != nil || len(batch.Failures) != 0 {
		t.Fatalf("repeated expired build: %+v %v", batch, err)
	}
	b.State, b.RunID, b.SourceSHA256 = catalog.BuildRunning, 7, "src"
	if err := s.UpdateBuild(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.State, b.LogSHA256, b.ReleaseID, b.FinishedAt, b.Message = catalog.BuildSucceeded, "log", 3, now.Add(time.Minute), "published"
	if err := s.UpdateBuild(ctx, b); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Build(ctx, b.ID); got != b {
		t.Errorf("after updates: %+v, want %+v", got, b)
	}
	if got, err := s.BuildByRelease(ctx, 3); err != nil || got.ID != b.ID {
		t.Errorf("by release: %+v %v", got, err)
	}
	for _, id := range []int64{0, 4} {
		if _, err := s.BuildByRelease(ctx, id); !errors.Is(err, catalog.ErrNotFound) {
			t.Errorf("by release %d: %v", id, err)
		}
	}
	b.State = catalog.BuildFailed
	if err := s.UpdateBuild(ctx, b); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("a finished build changed: %v", err)
	}
	if _, err := s.RestartBuild(ctx, b, "hash-4"); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("a build that succeeded was restarted: %v", err)
	}
	if _, err := s.Build(ctx, 9999); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("no such build: %v", err)
	}
	if bs, err := s.Builds(ctx, "gemini-lib", 10); err != nil || len(bs) != 1 || bs[0].ID != b.ID {
		t.Errorf("list: %+v %v", bs, err)
	}
}

func testScreenshots(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_000_000, 0).UTC()
	a, err := s.AddScreenshot(ctx, catalog.Screenshot{ProjectID: "gemini-lib", SHA256: "aa", Ext: ".png", Width: 640, Height: 480, Caption: "The bar", CreatedBy: owner.ID, CreatedAt: now})
	if err != nil || a.ID == 0 {
		t.Fatalf("add: %+v %v", a, err)
	}
	b, _ := s.AddScreenshot(ctx, catalog.Screenshot{ProjectID: "gemini-lib", SHA256: "bb", Ext: ".jpg", Width: 1, Height: 2, CreatedBy: owner.ID, CreatedAt: now})
	if got, err := s.Screenshots(ctx, "gemini-lib"); err != nil || len(got) != 2 || got[0] != a || got[1].ID != b.ID {
		t.Errorf("list: %+v %v", got, err)
	}
	if err := s.DeleteScreenshot(ctx, "bezgelor-field-kit", a.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("delete through another project: %v", err)
	}
	if err := s.DeleteScreenshot(ctx, "gemini-lib", a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Screenshots(ctx, "gemini-lib"); len(got) != 1 || got[0].ID != b.ID {
		t.Errorf("after delete: %+v", got)
	}
}

func testProjectIcon(t *testing.T, s catalog.Store) {
	seedCatalogue(t, s)
	if err := s.SetProjectIcon(ctx, "nope", "aa"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("an unknown project: %v", err)
	}
	if err := s.SetProjectIcon(ctx, "gemini-lib", "aa"); err != nil {
		t.Fatal(err)
	}
	p, err := s.Project(ctx, "gemini-lib")
	if err != nil || p.Icon != "aa" {
		t.Fatalf("set: %q %v", p.Icon, err)
	}
	p.Summary, p.Icon = "Edited", ""
	if err := s.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Project(ctx, "gemini-lib"); p.Icon != "aa" || p.Summary != "Edited" {
		t.Errorf("an edit of the details lost the picture: %+v", p)
	}
	if err := s.SetProjectIcon(ctx, "gemini-lib", ""); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Project(ctx, "gemini-lib"); p.Icon != "" {
		t.Errorf("after removing: %q", p.Icon)
	}
}

func testDeleteAndDependents(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	v230, _ := catalog.ParseVersion("2.3.0")
	deps, err := s.DependentReleases(ctx, "gemini-lib", v230)
	if err != nil || len(deps) != 1 || deps[0].ProjectID != "bezgelor-field-kit" || deps[0].Version.String() != "1.1.14" || deps[0].UploadedBy != owner.ID {
		t.Fatalf("dependents of gemini-lib 2.3.0: %+v %v", deps, err)
	}
	v231, _ := catalog.ParseVersion("2.3.1")
	if deps, _ := s.DependentReleases(ctx, "gemini-lib", v231); len(deps) != 0 {
		t.Errorf("another version has dependents: %+v", deps)
	}
	rel, _ := s.Release(ctx, "gemini-lib", v230)
	if used, err := s.FileInUse(ctx, "00"); err != nil || !used {
		t.Errorf("file in use: %v %v", used, err)
	}
	if gone, _ := s.FileDeleted(ctx, "00"); gone {
		t.Errorf("a file counts as deleted before any deletion")
	}
	if err := s.DeleteRelease(ctx, rel.ID, "Removed for legal reasons: a court order"); err != nil {
		t.Fatal(err)
	}
	if gone, err := s.FileDeleted(ctx, "00"); err != nil || !gone {
		t.Errorf("file deleted: %v %v", gone, err)
	}
	if got, _ := s.Release(ctx, "gemini-lib", v230); got.State != catalog.ReleaseDeleted || got.WithdrawnReason != "Removed for legal reasons: a court order" {
		t.Errorf("deleted: %+v", got)
	}
	if err := s.DeleteRelease(ctx, rel.ID, "again"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	fk, _ := catalog.ParseVersion("1.1.14")
	if fkr, _ := s.Release(ctx, "bezgelor-field-kit", fk); s.DeleteRelease(ctx, fkr.ID, "x") != nil {
		t.Fatal("delete the dependent")
	}
	if deps, _ := s.DependentReleases(ctx, "gemini-lib", v230); len(deps) != 0 {
		t.Errorf("a deleted release still depends: %+v", deps)
	}
	if used, _ := s.FileInUse(ctx, "ff"); used {
		t.Errorf("an unknown file in use")
	}
}

func testScanQueue(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	now := time.Unix(1_800_200_000, 0)
	mk := func(v, reason string) catalog.Release {
		ver, _ := catalog.ParseVersion(v)
		r, err := s.CreateRelease(ctx, catalog.Release{ProjectID: "gemini-lib", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: "22", FileSize: 1, FileName: "g.zip",
			State: catalog.ReleaseChecking, Checks: catalog.CheckedAddon, HoldReason: reason, UploadedBy: owner.ID, UploadAddr: "203.0.113.9", CreatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b := mk("3.0.0", ""), mk("3.1.0", "a new author")
	q, total, err := s.ReleasesInState(ctx, catalog.ReleaseChecking, 10, 0)
	if err != nil || total != 2 || q[0].ID != a.ID || q[0].Checks != catalog.CheckedAddon {
		t.Fatalf("scan queue: %+v %d %v", q, total, err)
	}
	before, _ := s.PublishedBy(ctx, owner.ID)
	if err := s.FinishCheck(ctx, a.ID, catalog.ReleasePublished, "", a.Checks|catalog.ScanClean, now, "k1", []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Release(ctx, "gemini-lib", a.Version)
	if got.State != catalog.ReleasePublished || got.Checks != catalog.CheckedAddon|catalog.ScanClean || got.KeyID != "k1" || got.PublishedAt.IsZero() {
		t.Errorf("published from the queue: %+v", got)
	}
	if n, _ := s.PublishedBy(ctx, owner.ID); n != before+1 {
		t.Errorf("published count %d, want %d", n, before+1)
	}
	if err := s.FinishCheck(ctx, a.ID, catalog.ReleasePublished, "", 0, now, "k1", nil); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("finishing twice: %v", err)
	}
	if err := s.FinishCheck(ctx, b.ID, catalog.ReleaseHeld, "a new author; the virus scanner could not check it", b.Checks|catalog.ScanUnavailable, now, "", nil); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Release(ctx, "gemini-lib", b.Version)
	if got.State != catalog.ReleaseHeld || got.Checks != catalog.CheckedAddon|catalog.ScanUnavailable || !strings.Contains(got.HoldReason, "could not check") {
		t.Errorf("held from the queue: %+v", got)
	}
	if err := s.FinishCheck(ctx, b.ID, catalog.ReleaseWithdrawn, "", 0, now, "", nil); err == nil {
		t.Error("a checked release cannot go to withdrawn")
	}
}

func testNativeBuilds(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	if err := s.MirrorProject(ctx, "nobody", "https://github.com/a/b", "projects/nobody"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("mirror of a missing project: %v", err)
	}
	if err := s.MirrorProject(ctx, "gemini-lib", "https://github.com/a/gemini", "projects/gemini-lib"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Project(ctx, "gemini-lib"); p.Repo != "https://github.com/a/gemini" || p.ForgeRepo != "projects/gemini-lib" || p.Discovery {
		t.Errorf("mirrored project: %+v", p)
	}
	if _, err := s.NativeBuild(ctx, "gemini-lib"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("no settings yet: %v", err)
	}
	at := time.Unix(1_800_300_000, 0)
	nb := catalog.NativeBuild{ProjectID: "gemini-lib", Recipe: "meson-mingw64", ClientBuild: 16042,
		Files: []catalog.NativeFile{{From: "build/version.dll", To: "version.dll"}, {From: "dist/settings.ini", To: "wsmod/settings.ini"}}, UpdatedBy: owner.ID, UpdatedAt: at}
	if err := s.SetNativeBuild(ctx, nb); err != nil {
		t.Fatal(err)
	}
	nb.Recipe, nb.Files = "meson-mingw64", nb.Files[:1]
	if err := s.SetNativeBuild(ctx, nb); err != nil {
		t.Fatal(err)
	}
	got, err := s.NativeBuild(ctx, "gemini-lib")
	if err != nil || got.ClientBuild != 16042 || len(got.Files) != 1 || got.Files[0] != (catalog.NativeFile{From: "build/version.dll", To: "version.dll"}) || !got.UpdatedAt.Equal(at) {
		t.Errorf("native build: %+v %v", got, err)
	}
	if err := s.SetNativeBuild(ctx, catalog.NativeBuild{ProjectID: "nobody", Recipe: "meson-mingw64"}); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("settings for a missing project: %v", err)
	}
	ver, _ := catalog.ParseVersion("4.0.0")
	files := []catalog.ReleaseFile{{Name: "version.dll", SHA256: "aa", Size: 10}, {Name: "wsmod/settings.ini", SHA256: "bb", Size: 2}}
	r, err := s.CreateRelease(ctx, catalog.Release{ProjectID: "gemini-lib", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: "33", FileSize: 1, FileName: "g.zip",
		State: catalog.ReleaseHeld, ClientBuild: 16042, Files: files, UploadedBy: owner.ID, CreatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	got2, err := s.Release(ctx, "gemini-lib", ver)
	if err != nil || got2.ClientBuild != 16042 || len(got2.Files) != 2 || got2.Files[1] != files[1] || got2.ID != r.ID {
		t.Errorf("native release: %+v %v", got2, err)
	}
	if all, _ := s.Releases(ctx, "gemini-lib", false); len(all) == 0 || all[0].Version != ver || len(all[0].Files) != 2 {
		t.Errorf("native release in the list: %+v", all)
	}
}

func testFingerprints(t *testing.T, s catalog.Store) {
	owner := seedCatalogue(t, s)
	before, err := s.Unfingerprinted(ctx, 100)
	if err != nil || len(before) == 0 {
		t.Fatalf("seeded releases without fingerprints: %d %v", len(before), err)
	}
	ver, _ := catalog.ParseVersion("5.0.0")
	files := []catalog.ReleaseFile{{Name: "Gemini/toc.xml", SHA256: "aa", Size: 3}}
	r, err := s.CreateRelease(ctx, catalog.Release{ProjectID: "gemini-lib", Version: ver, Channel: catalog.ChannelRelease, FileSHA256: "44", FileSize: 1, FileName: "g.zip",
		State: catalog.ReleasePublished, PublishedAt: time.Unix(1_800_400_000, 0), Files: files, FolderSHA256: "f1", UploadedBy: owner.ID, CreatedAt: time.Unix(1_800_400_000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ReleasesByFolder(ctx, []string{"f1", "nothing"})
	if err != nil || len(got) != 1 || got[0].ID != r.ID {
		t.Fatalf("by folder: %+v %v", got, err)
	}
	if one, _ := s.Release(ctx, "gemini-lib", ver); len(one.Files) != 1 || one.FolderSHA256 != "f1" {
		t.Errorf("addon release files: %+v", one)
	}
	old := before[0]
	if err := s.SetFingerprint(ctx, old.ID, "f0", []catalog.ReleaseFile{{Name: "X/toc.xml", SHA256: "bb", Size: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFingerprint(ctx, old.ID, "f9", nil); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("a second fingerprint: %v", err)
	}
	after, _ := s.Unfingerprinted(ctx, 100)
	if len(after) != len(before)-1 {
		t.Errorf("unfingerprinted %d after one, want %d", len(after), len(before)-1)
	}
	if got, _ := s.ReleasesByFolder(ctx, nil); got != nil {
		t.Errorf("no folders asked: %+v", got)
	}
}

func testUpstream(t *testing.T, s catalog.Store) {
	seedCatalogue(t, s)
	const id = "gemini-lib"
	if err := s.SetProjectRepo(ctx, id, "https://github.com/owner/project"); err != nil {
		t.Fatal(err)
	}
	ids, err := s.LinkedProjects(ctx)
	if err != nil || !reflect.DeepEqual(ids, []string{id}) {
		t.Fatalf("linked projects: %v %v", ids, err)
	}
	p, err := s.Project(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	c := catalog.UpstreamCheck{Tag: "v1.0.0", CheckedAt: time.Unix(1800300000, 0).UTC(), Fingerprints: []catalog.UpstreamDLL{{Name: "version.dll", SHA256: "abc", Archive: "123", Version: "1.0.0", Size: 100, ClientBuild: 16042}}}
	for _, msg := range []string{"", "check failed"} {
		c.Problem = msg
		if err := s.SaveUpstream(ctx, p, c); err != nil {
			t.Fatal(err)
		}
		got, err := s.Upstream(ctx, p)
		if err != nil || !reflect.DeepEqual(c, got) {
			t.Fatalf("stored observation: %+v %v", got, err)
		}
	}
	p.Repo = "https://github.com/other/project"
	if got, err := s.Upstream(ctx, p); err != nil || got.Tag != "" || len(got.Fingerprints) > 0 {
		t.Fatal("stale fingerprints after relink")
	}
	if err := s.SetProjectState(ctx, id, catalog.StateArchived); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.LinkedProjects(ctx); err != nil || len(ids) > 0 {
		t.Fatalf("archived: %v %v", ids, err)
	}
}

// Work started before archiving must not publish afterwards.
func testArchive(t *testing.T, s catalog.Store) {
	now := time.Unix(1800300000, 0).UTC()
	owner := seedCatalogue(t, s)
	const id = "gemini-lib"
	p, err := s.Project(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	r := catalog.Release{ProjectID: id, Channel: catalog.ChannelRelease, Version: catalog.Version{Major: 3}, State: catalog.ReleaseChecking, UploadedBy: owner.ID, CreatedAt: now}
	checking, err := s.CreateRelease(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	r.State = catalog.ReleaseHeld
	r.Version.Major++
	held, err := s.CreateRelease(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	p.State, p.ArchiveReason = catalog.StateArchived, "Built into the game"
	if err := s.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Project(ctx, id); err != nil || !got.ArchivedAddon() || got.ArchiveReason != p.ArchiveReason {
		t.Fatalf("archive: %v %v", got, err)
	}
	r.Version.Major++
	if _, err := s.CreateRelease(ctx, r); err == nil {
		t.Error("new upload accepted")
	}
	if err := s.ApproveRelease(ctx, held.ID, now, "", nil); err == nil {
		t.Error("held version approved")
	}
	if err := s.FinishCheck(ctx, checking.ID, catalog.ReleasePublished, "", 0, now, "", nil); err == nil {
		t.Error("scan published")
	}
	if err := s.FinishCheck(ctx, checking.ID, catalog.ReleaseHeld, "archived", 0, now, "", nil); err != nil {
		t.Errorf("hold after archive: %v", err)
	}
	if err := s.SetProjectState(ctx, id, catalog.StateListed); err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveRelease(ctx, held.ID, now, "", nil); err != nil {
		t.Errorf("approval after restore: %v", err)
	}
}

func testAddonSync(t *testing.T, s catalog.Store) {
	for _, name := range []string{"first", "second"} {
		now := time.Unix(1800000000, 0)
		u, err := s.CreateUserWithIdentity(ctx, catalog.User{DisplayName: name, CreatedAt: now}, catalog.Identity{Provider: "local", Subject: name, CreatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.StartSync(ctx, u.ID, name, 11); err != nil {
			t.Fatal(err)
		}
		if err = s.PairSync(ctx, name, "expired", 11); !errors.Is(err, catalog.ErrNotFound) {
			t.Fatal("expired", err)
		}
		if err = s.StartSync(ctx, u.ID, "new-"+name, 21); err != nil {
			t.Fatal(err)
		}
		if err = s.PairSync(ctx, name, "old", 10); !errors.Is(err, catalog.ErrNotFound) {
			t.Fatal("replaced", err)
		}
		if err = s.PairSync(ctx, "new-"+name, "device-"+name, 20); err != nil {
			t.Fatal(err)
		}
		if err = s.PairSync(ctx, "new-"+name, "reused", 20); !errors.Is(err, catalog.ErrNotFound) {
			t.Fatal("reused", err)
		}
	}
	if err := s.WriteSync(ctx, "device-first", 0, `{"kit":"beta"}`); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteSync(ctx, "device-first", 0, "{}"); !errors.Is(err, catalog.ErrConflict) {
		t.Fatal("stale", err)
	}
	if rev, list, err := s.ReadSync(ctx, "device-second"); err != nil || rev != 0 || list != "{}" {
		t.Fatal("other account", rev, list, err)
	}
}
