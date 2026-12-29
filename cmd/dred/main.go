// Command dred runs the DRED catalogue server and its admin tasks.
//
//	dred serve          [-config dred.json]
//	dred migrate        [-config dred.json]
//	dred user add-local [-config dred.json] NAME     (password read from standard input)
//	dred role grant     [-config dred.json] PROVIDER:SUBJECT ROLE
//	dred role revoke    [-config dred.json] PROVIDER:SUBJECT ROLE
//	dred seed-fieldkit  [-config dred.json] [-zip FILE] [-owner PROVIDER:SUBJECT]
//	dred import         [-config dred.json] -owner PROVIDER:SUBJECT [-yes] LIST.json
//	dred sign-again     [-config dred.json] [-yes]
//	dred signer init    -key FILE
//	dred signer serve   -key FILE -socket FILE -log FILE
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dred/internal/auth"
	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/fieldkit"
	"dred/internal/pgstore"
	"dred/internal/plugins"
	"dred/internal/resign"
	"dred/internal/signing"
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
  dred publish-plugin [-config FILE] -owner PROVIDER:SUBJECT MANIFEST.json
  dred seed-fieldkit  [-config FILE] [-zip FILE] [-owner PROVIDER:SUBJECT]
  dred import         [-config FILE] -owner PROVIDER:SUBJECT [-yes] LIST.json    (check a list of addons; -yes lists and publishes them)
  dred build-native   [-config FILE] -owner PROVIDER:SUBJECT PROJECT TAG    (dispatch a GitHub Actions build or print private runner parameters including a secret token)
  dred sign-again     [-config FILE] [-yes]    (list published releases the signer's current key has not signed; -yes signs them)
  dred signer init    -key FILE                       (make the signing key; prints its id and public key)
  dred signer serve   -key FILE -socket FILE -log FILE (the signing service, a process of its own)

Configuration: a JSON file (-config, or $DRED_CONFIG), then DRED_* environment variables.`

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, rest := args[0], args[1:]
	if cmd == "signer" {
		return signerCmd(rest)
	}
	if (cmd == "user" || cmd == "role") && len(rest) > 0 {
		cmd, rest = cmd+" "+rest[0], rest[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("DRED_CONFIG"), "configuration file (JSON)")
	zipPath := fs.String("zip", "", "seed-fieldkit: a real Field Kit zip instead of the fixture")
	owner := fs.String("owner", "", "seed-fieldkit, import, build-native, publish-plugin: PROVIDER:SUBJECT of the listing's owner")
	yes := fs.Bool("yes", false, "sign-again, import: do it, rather than only say what would be done")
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
	case "publish-plugin":
		if fs.NArg() != 1 || *owner == "" {
			return errors.New(usage)
		}
		manifest, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return err
		}
		if cfg.SignerSocket == "" {
			return errors.New("publish-plugin requires signer_socket")
		}
		sg, err := signing.Dial(ctx, cfg.SignerSocket)
		if err != nil {
			return err
		}
		bs, err := blob.New(cfg.FilesDir())
		if err != nil {
			return err
		}
		maintainer, err := lookup(ctx, st, *owner)
		if err != nil {
			return err
		}
		created, err := plugins.Publish(ctx, st, bs, time.Now(), sg, maintainer, manifest)
		if err != nil {
			return err
		}
		if created {
			fmt.Println("Plugin published")
		} else {
			fmt.Println("Plugin is already listed")
		}
		return nil
	case "seed-fieldkit":
		return seedFieldKit(ctx, cfg, st, *zipPath, *owner)
	case "import":
		if fs.NArg() != 1 || *owner == "" {
			return errors.New(usage)
		}
		return importList(ctx, cfg, st, *owner, fs.Arg(0), *yes)
	case "build-native":
		if fs.NArg() != 2 || *owner == "" {
			return errors.New(usage)
		}
		return buildNative(ctx, cfg, st, *owner, fs.Arg(0), fs.Arg(1))
	case "sign-again":
		return signAgain(ctx, cfg, st, *yes)
	}
	return errors.New(usage)
}

// signerCmd runs "dred signer init" and "dred signer serve": the signing key
// and the service that holds it, which need no database or configuration.
func signerCmd(args []string) error {
	if len(args) == 0 || (args[0] != "init" && args[0] != "serve") {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("signer "+args[0], flag.ContinueOnError)
	key := fs.String("key", "", "the signing key file")
	socket := fs.String("socket", "", "serve: the unix socket to answer on")
	logPath := fs.String("log", "", "serve: the log of everything signed")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *key == "" {
		return errors.New("signer: -key FILE is needed")
	}
	if args[0] == "init" {
		pub, err := signing.GenerateKeyFile(*key)
		if err != nil {
			return err
		}
		fmt.Printf("key id     %s\npublic key %s\nwrote the private key to %s (mode 600): back it up, and keep it off the web server's account\n",
			signing.KeyID(pub), base64.StdEncoding.EncodeToString(pub), *key)
		return nil
	}
	if *socket == "" || *logPath == "" {
		return errors.New("signer serve: -socket FILE and -log FILE are needed")
	}
	priv, err := signing.LoadKeyFile(*key)
	if err != nil {
		return err
	}
	svc, err := signing.NewService(priv, *logPath)
	if err != nil {
		return err
	}
	defer svc.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(os.Stderr, "signing service, key %s, on %s\n", svc.KeyID(), *socket)
	return signing.Serve(ctx, *socket, svc)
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
	s, err := newServer(ctx, cfg, st, log)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: cfg.Listen, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	go expireAddresses(ctx, st, log)
	go s.RunUpstreams(ctx)
	go s.RunModerationAlerts(ctx)
	go s.RunScans(ctx) // does nothing when no scan command is configured
	go s.Backfill(ctx) // fingerprints of releases stored before they were kept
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

// Run on startup (including after a backup restore) and even on a quiet site.
func expireAddresses(ctx context.Context, st catalog.Store, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := st.ExpireAddresses(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Error("clearing old audit and upload addresses", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// newServer builds the web application with its files and its signer.
func newServer(ctx context.Context, cfg config.Config, st catalog.Store, log *slog.Logger) (*web.Server, error) {
	blobs, err := blob.New(cfg.FilesDir())
	if err != nil {
		return nil, err
	}
	s, err := web.New(cfg, st, blobs, auth.New(cfg.Providers), log)
	if err != nil {
		return nil, err
	}
	if cfg.SignerSocket != "" {
		sg, err := signing.Dial(ctx, cfg.SignerSocket)
		if err != nil {
			return nil, err // a DRED set up to sign does not publish unsigned releases by accident
		}
		s.SetSigner(sg)
		log.Info("signing releases", "key_id", sg.KeyID())
	}
	return s, nil
}

// importList checks the addons in a list, and with yes lists and publishes them.
func importList(ctx context.Context, cfg config.Config, st catalog.Store, owner, list string, yes bool) error {
	b, err := os.ReadFile(list)
	if err != nil {
		return err
	}
	var ls []web.Listing
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ls); err != nil {
		return fmt.Errorf("%s: %w", list, err)
	}
	u, err := lookup(ctx, st, owner)
	if err != nil {
		return err
	}
	s, err := newServer(ctx, cfg, st, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		return err
	}
	defer s.Wait()
	read := func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(filepath.Dir(list), name)) }
	bad := 0
	for _, l := range ls {
		did, err := s.ImportListing(ctx, u, l, read, !yes)
		if err != nil {
			bad++
			did = "REFUSED: " + err.Error()
		}
		fmt.Printf("%s: %s\n", l.ID, did)
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d refused", bad, len(ls))
	}
	if !yes {
		fmt.Println("nothing was changed: run it again with -yes")
	}
	return nil
}

// buildNative records a build to be started by hand, and prints what its run needs.
func buildNative(ctx context.Context, cfg config.Config, st catalog.Store, owner, project, tag string) error {
	u, err := lookup(ctx, st, owner)
	if err != nil {
		return err
	}
	s, err := newServer(ctx, cfg, st, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		return err
	}
	defer s.Wait()
	in, err := s.BuildByHand(ctx, u, project, tag)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(in)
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
		return fmt.Errorf("role %q: want dred.publish, dred.unlimited_drafts, dred.moderate or dred.admin", r)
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

// signAgain signs the published releases the signing service's current key has not signed.
func signAgain(ctx context.Context, cfg config.Config, st catalog.Store, yes bool) error {
	if cfg.SignerSocket == "" {
		return errors.New("sign-again: no signer_socket is configured")
	}
	sg, err := signing.Dial(ctx, cfg.SignerSocket)
	if err != nil {
		return err
	}
	blobs, err := blob.New(cfg.FilesDir())
	if err != nil {
		return err
	}
	good, results, err := resign.Run(ctx, st, blobs, sg, yes)
	failed := 0
	for _, r := range results {
		name, from := r.Release.ProjectID+" "+r.Release.Version.String(), "not signed before"
		if r.Release.KeyID != "" {
			from = "had key " + r.Release.KeyID
		}
		switch {
		case r.Err != nil:
			failed++
			fmt.Printf("refused     %s (%s): %v\n", name, from, r.Err)
		case yes:
			fmt.Printf("signed      %s (%s)\n", name, from)
			st.Audit(ctx, catalog.AuditEntry{Action: "release.sign", Target: "project:" + r.Release.ProjectID + "@" + r.Release.Version.String(), Detail: from + ", now " + sg.KeyID() + " (by dred sign-again)"})
		default:
			fmt.Printf("would sign  %s (%s)\n", name, from)
		}
	}
	if err != nil {
		return err
	}
	fmt.Printf("key %s: %d releases were signed by it already, %d were not\n", sg.KeyID(), good, len(results))
	if failed > 0 {
		return fmt.Errorf("sign-again: %d releases refused; the app will not install them", failed)
	}
	if !yes && len(results) > 0 {
		fmt.Println("nothing was changed: run it again with -yes to sign them")
	}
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
	var sg signing.Signer
	if cfg.SignerSocket != "" {
		c, err := signing.Dial(ctx, cfg.SignerSocket)
		if err != nil {
			return err
		}
		sg = c
	}
	created, err := fieldkit.Seed(ctx, st, blobs, data, owners, time.Now(), sg)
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
