// Package pgstore opens DRED's catalogue in a PostgreSQL database, through
// pgx's database/sql driver. The SQL itself is in sqlstore.
//
// DRED gets its own database and login role on the server, never a schema in
// another application's database: give the role rights on that database only.
package pgstore

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"

	"dred/internal/sqlstore"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Migrations is the PostgreSQL schema, one NNNN_name.sql file per version.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		panic(err) // the embed pattern guarantees the directory
	}
	return sub
}

// migrateLock serialises migrations across servers sharing the database; the
// key is arbitrary but fixed ("DRED" in ASCII).
const migrateLock = `SELECT pg_advisory_xact_lock(1146242372)`

// Open connects with a PostgreSQL URL or key=value string and applies any
// pending migrations.
func Open(ctx context.Context, dsn string) (*sqlstore.Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	s, err := sqlstore.New(ctx, db, sqlstore.Dialect{Rebind: sqlstore.Rebind, IsUnique: isUnique, Migrations: Migrations(), MigrateLock: migrateLock})
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// isUnique: SQLSTATE 23505, unique_violation (primary keys included).
func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}
