package pgstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"

	"dred/internal/catalog"
	"dred/internal/sqlitestore"
	"dred/internal/sqlstore"
	"dred/internal/storetest"
)

// testDSN is a PostgreSQL URL where the tests may create and drop schemas,
// such as postgres://postgres:postgres@127.0.0.1:5432/postgres. Without it the
// tests skip.
func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("DRED_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("DRED_TEST_POSTGRES is not set")
	}
	return dsn
}

// open gives each test a store in a fresh schema of its own, dropped after,
// and the URL that reaches it.
func open(t *testing.T) (*sqlstore.Store, string) {
	t.Helper()
	dsn := testDSN(t)
	ctx := context.Background()
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	b := make([]byte, 6)
	rand.Read(b)
	schema := "dred_test_" + hex.EncodeToString(b)
	if _, err := admin.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.ExecContext(context.Background(), `DROP SCHEMA `+schema+` CASCADE`) })
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("DRED_TEST_POSTGRES must be a URL: %v", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	s, err := Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, u.String()
}

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) catalog.Store { s, _ := open(t); return s })
}

func TestMigrateIsIdempotent(t *testing.T) {
	ctx := context.Background()
	first, dsn := open(t)
	want, err := sqlstore.Migrations(Migrations())
	if err != nil {
		t.Fatal(err)
	}
	// A second server opening the same database applies nothing new.
	second, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for i, s := range []*sqlstore.Store{first, second} {
		if v, err := s.SchemaVersion(ctx); err != nil || v != len(want) {
			t.Fatalf("store %d: schema version %d, %v; want %d", i, v, err, len(want))
		}
	}
}

// The two schemas move together: the same versions under the same names.
func TestMigrationsMatchSQLite(t *testing.T) {
	pg, err := sqlstore.Migrations(Migrations())
	if err != nil {
		t.Fatal(err)
	}
	lite, err := sqlstore.Migrations(sqlitestore.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pg, " ") != strings.Join(lite, " ") {
		t.Fatalf("PostgreSQL %v, SQLite %v", pg, lite)
	}
}
