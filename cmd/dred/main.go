// Command dred runs the DRED catalogue server and its admin tasks.
//
//	dred serve          [-config dred.json]
//	dred migrate        [-config dred.json]
//	dred user add-local [-config dred.json] NAME     (password read from standard input)
//	dred role grant     [-config dred.json] PROVIDER:SUBJECT ROLE
//	dred role revoke    [-config dred.json] PROVIDER:SUBJECT ROLE
//	dred seed-fieldkit  [-config dred.json] [-zip FILE] [-owner PROVIDER:SUBJECT]
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"dred/internal/auth"
	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/fieldkit"
	"dred/internal/pgstore"
	"dred/internal/sqlitestore"
	"dred/internal/sqlstore"
	"dred/internal/web"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dred:", err)
		os.Exit(1)
	}
}

const usage = `usage:
  dred serve          [-config FILE]
  dred migrate        [-config FILE]
  dred user add-local [-config FILE] NAME      (password on standard input)
  dred role grant     [-config FILE] PROVIDER:SUBJECT ROLE
  dred role revoke    [-config FILE] PROVIDER:SUBJECT ROLE
  dred seed-fieldkit  [-config FILE] [-zip FILE] [-owner PROVIDER:SUBJECT]

Configuration: a JSON file (-config, or $DRED_CONFIG), then DRED_* environment variables.`

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, rest := args[0], args[1:]
	if (cmd == "user" || cmd == "role") && len(rest) > 0 {
		cmd, rest = cmd+" "+rest[0], rest[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("DRED_CONFIG"), "configuration file (JSON)")
	zipPath := fs.String("zip", "", "seed-fieldkit: a real Field Kit zip instead of the fixture")
	owner := fs.String("owner", "", "seed-fieldkit: PROVIDER:SUBJECT of the listing's owner")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	cfg, err := config.Load(*cfgPath, os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return err
	}
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	switch cmd {
	case "serve":
		return serve(ctx, cfg, st)
	case "migrate":
		v, err := st.SchemaVersion(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("schema at version %d\n", v)
		return nil
	case "user add-local":
		if fs.NArg() != 1 {
			return errors.New(usage)
		}
		return addLocal(ctx, st, fs.Arg(0))
	case "role grant", "role revoke":
		if fs.NArg() != 2 {
			return errors.New(usage)
		}
		return changeRole(ctx, st, cmd == "role grant", fs.Arg(0), catalog.Role(fs.Arg(1)))
	case "seed-fieldkit":
		return seedFieldKit(ctx, cfg, st, *zipPath, *owner)
	}
	return errors.New(usage)
}

// openStore opens PostgreSQL when configured, else the SQLite file.
func openStore(ctx context.Context, cfg config.Config) (*sqlstore.Store, error) {
	if cfg.Postgres != "" {
		st, err := pgstore.Open(ctx, cfg.Postgres)
		if err != nil {
			return nil, fmt.Errorf("postgres: %w", err)
		}
		return st, nil
	}
	st, err := sqlitestore.Open(ctx, cfg.DatabasePath())
	if err != nil {
		return nil, fmt.Errorf("database %s: %w", cfg.DatabasePath(), err)
	}
	return st, nil
}

func serve(ctx context.Context, cfg config.Config, st catalog.Store) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	blobs, err := blob.New(cfg.FilesDir())
	if err != nil {
		return err
	}
	s, err := web.New(cfg, st, blobs, auth.New(cfg.Providers), log)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: cfg.Listen, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("DRED listening", "addr", cfg.Listen, "base_url", cfg.BaseURL, "providers", len(cfg.Providers), "local_passwords", cfg.LocalPasswords)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}

func addLocal(ctx context.Context, st catalog.Store, name string) error {
	if !catalog.ValidProjectID(name) {
		return errors.New("name: lower case letters, digits and dashes")
	}
	fmt.Fprint(os.Stderr, "password (12 characters or more): ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return fmt.Errorf("reading password: %w", err)
	}
	hash, err := auth.HashPassword(strings.TrimRight(line, "\r\n"))
	if err != nil {
		return err
	}
	u, err := st.UserByIdentity(ctx, config.LocalProvider, name)
	if errors.Is(err, catalog.ErrNotFound) {
		now := time.Now()
		u, err = st.CreateUserWithIdentity(ctx, catalog.User{DisplayName: name, CreatedAt: now}, catalog.Identity{Provider: config.LocalProvider, Subject: name, CreatedAt: now})
		if err != nil {
			return err
		}
		st.Audit(ctx, catalog.AuditEntry{Action: "account.create", Target: "local:" + name, Detail: "by dred user add-local"})
	} else if err != nil {
		return err
	}
	if err := st.SetLocalPassword(ctx, name, hash); err != nil {
		return err
	}
	st.Audit(ctx, catalog.AuditEntry{Action: "password.set", Target: "local:" + name, Detail: "by dred user add-local"})
	fmt.Printf("local account %q is user %d\n", name, u.ID)
	return nil
}

func lookup(ctx context.Context, st catalog.Store, who string) (catalog.User, error) {
	prov, sub, ok := strings.Cut(who, ":")
	if !ok {
		return catalog.User{}, fmt.Errorf("%q: want PROVIDER:SUBJECT, such as local:kaihanga", who)
	}
	u, err := st.UserByIdentity(ctx, prov, sub)
	if errors.Is(err, catalog.ErrNotFound) {
		return catalog.User{}, fmt.Errorf("no account signs in as %s (it is made at first sign-in)", who)
	}
	return u, err
}

func changeRole(ctx context.Context, st catalog.Store, grant bool, who string, r catalog.Role) error {
	if !r.Valid() {
		return fmt.Errorf("role %q: want dred.publish, dred.moderate or dred.admin", r)
	}
	u, err := lookup(ctx, st, who)
	if err != nil {
		return err
	}
	action := "role.revoke"
	if grant {
		action = "role.grant"
		err = st.GrantRole(ctx, u.ID, r, 0)
	} else {
		err = st.RevokeRole(ctx, u.ID, r)
	}
	if err != nil {
		return err
	}
	st.Audit(ctx, catalog.AuditEntry{Action: action, Target: fmt.Sprintf("user:%d", u.ID), Detail: string(r) + " (by the dred command)"})
	roles, _ := st.Roles(ctx, u.ID)
	fmt.Printf("user %d (%s): %v\n", u.ID, u.DisplayName, roles)
	return nil
}

func seedFieldKit(ctx context.Context, cfg config.Config, st catalog.Store, zipPath, owner string) error {
	data, err := fieldkit.FixtureZip()
	if err != nil {
		return err
	}
	if zipPath != "" {
		if data, err = os.ReadFile(zipPath); err != nil {
			return err
		}
	}
	var owners []int64
	if owner != "" {
		u, err := lookup(ctx, st, owner)
		if err != nil {
			return err
		}
		owners = append(owners, u.ID)
	}
	blobs, err := blob.New(cfg.FilesDir())
	if err != nil {
		return err
	}
	created, err := fieldkit.Seed(ctx, st, blobs, data, owners, time.Now())
	if err != nil {
		return err
	}
	if !created {
		fmt.Println("the Field Kit is already listed at that version; nothing to do")
		return nil
	}
	st.Audit(ctx, catalog.AuditEntry{Action: "release.publish", Target: "project:" + fieldkit.ProjectID, Detail: "seeded by dred seed-fieldkit"})
	fmt.Printf("listed %s at %s/p/%s\n", fieldkit.ProjectID, cfg.BaseURL, fieldkit.ProjectID)
	return nil
}
