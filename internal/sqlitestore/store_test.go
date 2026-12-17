package sqlitestore

import (
	"context"
	"path/filepath"
	"testing"

	"dred/internal/catalog"
	"dred/internal/sqlstore"
	"dred/internal/storetest"
)

func open(t *testing.T) *sqlstore.Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "dred.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var ctx = context.Background()

func TestMigrateIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dred.db")
	for i := 0; i < 2; i++ {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		v, err := s.SchemaVersion(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if v != len(migrationFiles(t)) {
			t.Fatalf("schema version %d, want %d", v, len(migrationFiles(t)))
		}
		s.Close()
	}
}

func migrationFiles(t *testing.T) []string {
	m, err := sqlstore.Migrations(Migrations())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) catalog.Store { return open(t) })
}
