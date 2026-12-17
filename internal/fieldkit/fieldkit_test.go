package fieldkit

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"dred/internal/addonzip"
	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/sqlitestore"
)

func TestFixtureZip(t *testing.T) {
	a, err := FixtureZip()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := FixtureZip()
	if !bytes.Equal(a, b) {
		t.Fatal("the fixture zip is not byte-for-byte reproducible")
	}
	m, err := addonzip.Inspect(a)
	if err != nil {
		t.Fatal(err)
	}
	if m.Folder != "BezgelorFieldKit" || m.Version.String() != "1.1.14" || m.APIVersions[0] != 16 || m.DRED == nil || m.DRED.ID != ProjectID {
		t.Fatalf("fixture manifest %+v", m)
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := sqlitestore.Open(ctx, filepath.Join(dir, "dred.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	bs, _ := blob.New(filepath.Join(dir, "files"))
	data, _ := FixtureZip()
	now := time.Unix(1_800_000_000, 0)
	tests := []struct {
		name        string
		wantCreated bool
	}{{"first", true}, {"again", false}}
	for _, tt := range tests {
		created, err := Seed(ctx, st, bs, data, nil, now, nil)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if created != tt.wantCreated {
			t.Fatalf("%s: created %v, want %v", tt.name, created, tt.wantCreated)
		}
	}
	p, err := st.Project(ctx, ProjectID)
	if err != nil || p.State != catalog.StateListed || p.Author != "Bezgelor" || p.License != "AGPL-3.0-only" || p.Kind != catalog.KindAddon {
		t.Fatalf("project %+v, %v", p, err)
	}
	rs, _ := st.Releases(ctx, ProjectID, true)
	// Published when the zip was built, not when it was seeded.
	if built := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC); len(rs) == 1 && !rs[0].PublishedAt.Equal(built) {
		t.Errorf("published %v, want %v", rs[0].PublishedAt, built)
	}
	if len(rs) != 1 || rs[0].Version.String() != "1.1.14" || rs[0].Bezgelor != ">= 1.2.0" || rs[0].FileName != "BezgelorFieldKit-1.1.14.zip" {
		t.Fatalf("releases %+v", rs)
	}
	f, err := bs.Open(rs[0].FileSHA256, ".zip")
	if err != nil {
		t.Fatalf("file not stored: %v", err)
	}
	f.Close()
	// A zip of another addon is refused.
	other := []byte("not a zip")
	if _, err := Seed(ctx, st, bs, other, nil, now, nil); err == nil {
		t.Fatal("seeding garbage succeeded")
	}
}
