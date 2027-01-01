// Package sqlstore holds the SQL behind catalog.Store, shared by the SQLite
// and PostgreSQL stores. Queries are written once, with ? placeholders, in SQL
// both databases accept; a Dialect says how to bind them, how a unique
// violation looks, and which migrations build the schema.
package sqlstore

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"dred/internal/catalog"
)

// Dialect is what differs between databases.
type Dialect struct {
	// Rebind turns ? placeholders into the database's own; nil keeps them.
	Rebind func(query string) string
	// IsUnique reports a primary key or unique constraint violation.
	IsUnique func(err error) bool
	// Migrations holds NNNN_name.sql files at its root, applied in order.
	Migrations fs.FS
	// MigrateLock, if set, runs first in each migration's transaction (a
	// PostgreSQL advisory lock, so two servers starting at once take turns).
	MigrateLock string
}

// Store implements catalog.Store over a database/sql handle.
type Store struct {
	db *conn
	d  Dialect
}

var _ catalog.Store = (*Store)(nil)

// New wraps db and applies any pending migrations. On error db stays open.
func New(ctx context.Context, db *sql.DB, d Dialect) (*Store, error) {
	if d.Rebind == nil {
		d.Rebind = func(q string) string { return q }
	}
	s := &Store{db: &conn{db, d.Rebind}, d: d}
	if err := s.migrate(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.raw.Close() }

// conn and txn rebind every query on its way to the database.
type conn struct {
	raw    *sql.DB
	rebind func(string) string
}

func (c *conn) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return c.raw.ExecContext(ctx, c.rebind(q), args...)
}

func (c *conn) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return c.raw.QueryContext(ctx, c.rebind(q), args...)
}

func (c *conn) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return c.raw.QueryRowContext(ctx, c.rebind(q), args...)
}

func (c *conn) BeginTx(ctx context.Context, o *sql.TxOptions) (*txn, error) {
	t, err := c.raw.BeginTx(ctx, o)
	if err != nil {
		return nil, err
	}
	return &txn{t, c.rebind}, nil
}

type txn struct {
	raw    *sql.Tx
	rebind func(string) string
}

func (t *txn) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return t.raw.ExecContext(ctx, t.rebind(q), args...)
}

func (t *txn) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return t.raw.QueryRowContext(ctx, t.rebind(q), args...)
}

func (t *txn) Commit() error   { return t.raw.Commit() }
func (t *txn) Rollback() error { return t.raw.Rollback() }

// Migrations lists the migration files of fsys in order.
func Migrations(fsys fs.FS) ([]string, error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// Rebind numbers ? placeholders as $1, $2, ... for PostgreSQL. DRED's queries
// put no ? inside string literals or comments, so a plain scan is enough.
func Rebind(q string) string {
	var b strings.Builder
	n := 0
	for i := 0; i < len(q); i++ {
		if q[i] == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteByte(q[i])
	}
	return b.String()
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	cur, err := s.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	names, err := Migrations(s.d.Migrations)
	if err != nil {
		return err
	}
	for i, name := range names {
		v := i + 1
		if prefix := fmt.Sprintf("%04d_", v); !strings.HasPrefix(name, prefix) {
			return fmt.Errorf("migration %s: want prefix %s", name, prefix)
		}
		if v <= cur {
			continue
		}
		body, err := fs.ReadFile(s.d.Migrations, name)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if s.d.MigrateLock != "" {
			if _, err := tx.raw.ExecContext(ctx, s.d.MigrateLock); err != nil {
				tx.Rollback()
				return err
			}
			// Another server may have applied it while this one waited.
			var done int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, v).Scan(&done); err != nil {
				tx.Rollback()
				return err
			}
			if done > 0 {
				tx.Rollback()
				continue
			}
		}
		// The body runs as written, never rebound: migrations hold no placeholders.
		if _, err := tx.raw.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, time.Now().Unix()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// SchemaVersion is the number of migrations applied.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	return int(v.Int64), err
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.ErrNotFound
	}
	return err
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Accounts ---------------------------------------------------------------

func (s *Store) UserByIdentity(ctx context.Context, provider, subject string) (catalog.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx, `SELECT u.id, u.display_name, u.email, u.created_at, u.banned, u.handle
		FROM users u JOIN identities i ON i.user_id = u.id WHERE i.provider = ? AND i.subject = ?`, provider, subject))
}

func (s *Store) User(ctx context.Context, id int64) (catalog.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx, `SELECT id, display_name, email, created_at, banned, handle FROM users WHERE id = ?`, id))
}

const displayNameTaken = `EXISTS (SELECT 1 FROM users o WHERE LOWER(o.display_name) = LOWER(?))`

func (s *Store) DisplayNameTaken(ctx context.Context, name string) (bool, error) {
	var taken bool
	err := s.db.QueryRowContext(ctx, "SELECT "+displayNameTaken, name).Scan(&taken)
	return taken, err
}

// Names are not unique in the database, as other providers' names may repeat, so two
// people choosing the same one in the same instant may both get it.
func (s *Store) SetDisplayName(ctx context.Context, userID int64, name string) error {
	err := oneRow(s.db.ExecContext(ctx, `UPDATE users SET display_name = ? WHERE id = ? AND display_name = '' AND banned = 0
		AND NOT `+displayNameTaken, name, userID, name))
	if !errors.Is(err, catalog.ErrNotFound) {
		return err
	}
	u, err := s.User(ctx, userID)
	if err != nil {
		return err
	}
	if u.DisplayName != "" {
		return catalog.ErrConflict
	}
	return catalog.ErrNameTaken
}

func (s *Store) SetHandle(ctx context.Context, userID int64, handle string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET handle = ? WHERE id = ? AND handle = ''`, handle, userID)
	if s.d.IsUnique(err) {
		return catalog.ErrNameTaken
	}
	if err := oneRow(res, err); !errors.Is(err, catalog.ErrNotFound) {
		return err
	}
	if _, err := s.User(ctx, userID); err != nil {
		return err
	}
	return catalog.ErrConflict
}

func (s *Store) UserByHandle(ctx context.Context, handle string) (catalog.User, error) {
	if handle == "" {
		return catalog.User{}, catalog.ErrNotFound
	}
	return s.scanUser(s.db.QueryRowContext(ctx, `SELECT id, display_name, email, created_at, banned, handle FROM users WHERE handle = ?`, handle))
}

func (s *Store) scanUser(row *sql.Row) (catalog.User, error) {
	var u catalog.User
	var created int64
	var banned int
	if err := row.Scan(&u.ID, &u.DisplayName, &u.Email, &created, &banned, &u.Handle); err != nil {
		return catalog.User{}, notFound(err)
	}
	u.CreatedAt, u.Banned = fromUnix(created), banned != 0
	return u, nil
}

func (s *Store) CreateUserWithIdentity(ctx context.Context, u catalog.User, id catalog.Identity) (catalog.User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return catalog.User{}, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `INSERT INTO users (display_name, email, created_at) VALUES (?, ?, ?) RETURNING id`,
		u.DisplayName, u.Email, unix(u.CreatedAt)).Scan(&u.ID); err != nil {
		return catalog.User{}, err
	}
	id.UserID = u.ID
	if err := s.insertIdentity(ctx, tx, id); err != nil {
		return catalog.User{}, err
	}
	return u, tx.Commit()
}

func (s *Store) insertIdentity(ctx context.Context, ex interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id catalog.Identity) error {
	_, err := ex.ExecContext(ctx, `INSERT INTO identities (provider, subject, user_id, email, email_verified, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id.Provider, id.Subject, id.UserID, id.Email, b2i(id.EmailVerified), unix(id.CreatedAt))
	if s.d.IsUnique(err) {
		return catalog.ErrConflict
	}
	return err
}

func (s *Store) LinkIdentity(ctx context.Context, id catalog.Identity) error {
	return s.insertIdentity(ctx, s.db, id)
}

func (s *Store) LinkUnfinishedIdentity(ctx context.Context, id catalog.Identity) (int64, error) {
	// GitHub proves the account ID without an email claim. Never accept an
	// unverified address or drop a previous verification on an explicit link.
	if id.Provider == "local" || (!id.EmailVerified && id.Email != "") {
		return 0, catalog.ErrConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// Keep the unused ID for audit history and invalidate even a sign-in
	// already in flight. Never transfer sessions or account privileges.
	var old int64
	err = tx.QueryRowContext(ctx, `UPDATE users SET email = '', banned = 1
		WHERE id = (SELECT user_id FROM identities WHERE provider = ? AND subject = ?
			AND (? = 1 OR (email_verified = 0 AND email = '')))
		AND banned = 0 AND display_name = '' AND handle = '' AND terms_version = ''
		AND (SELECT COUNT(*) FROM identities WHERE user_id = users.id) = 1
		AND NOT EXISTS (SELECT 1 FROM roles WHERE user_id = users.id)
		AND NOT EXISTS (SELECT 1 FROM project_owners WHERE user_id = users.id)
		AND NOT EXISTS (SELECT 1 FROM two_step WHERE user_id = users.id)
		AND EXISTS (SELECT 1 FROM users dest WHERE dest.id = ? AND dest.banned = 0 AND dest.display_name <> '')
		AND NOT EXISTS (SELECT 1 FROM identities WHERE user_id = ? AND provider = ?)
		RETURNING id`, id.Provider, id.Subject, b2i(id.EmailVerified), id.UserID, id.UserID, id.Provider).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, catalog.ErrConflict
	}
	if err != nil {
		return 0, err
	}
	if err := oneRow(tx.ExecContext(ctx, `UPDATE identities SET user_id = ?, email = ?, email_verified = ?, created_at = ?
		WHERE provider = ? AND subject = ? AND user_id = ?`, id.UserID, id.Email, b2i(id.EmailVerified), unix(id.CreatedAt), id.Provider, id.Subject, old)); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, old); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM login_states WHERE link_user_id = ?`, old); err != nil {
		return 0, err
	}
	return old, tx.Commit()
}

func (s *Store) UpdateIdentityEmail(ctx context.Context, provider, subject, email string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var user int64
	var old string
	var verified int
	if err := tx.QueryRowContext(ctx, `SELECT user_id, email, email_verified FROM identities WHERE provider = ? AND subject = ?`,
		provider, subject).Scan(&user, &old, &verified); err != nil {
		return false, notFound(err)
	}
	if old == email && verified != 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE identities SET email = ?, email_verified = 1 WHERE provider = ? AND subject = ?`, email, provider, subject); err != nil {
		return false, err
	}
	// The account's own copy follows, unless it came from another identity.
	if _, err := tx.ExecContext(ctx, `UPDATE users SET email = ? WHERE id = ? AND email = ?`, email, user, old); err != nil {
		return false, err
	}
	return old != email, tx.Commit()
}

func (s *Store) Identities(ctx context.Context, userID int64) ([]catalog.Identity, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider, subject, user_id, email, email_verified, created_at FROM identities WHERE user_id = ? ORDER BY created_at, provider`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.Identity
	for rows.Next() {
		var i catalog.Identity
		var ev int
		var created int64
		if err := rows.Scan(&i.Provider, &i.Subject, &i.UserID, &i.Email, &ev, &created); err != nil {
			return nil, err
		}
		i.EmailVerified, i.CreatedAt = ev != 0, fromUnix(created)
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Store) SetLocalPassword(ctx context.Context, subject, hash string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO local_passwords (subject, hash) VALUES (?, ?)
		ON CONFLICT (subject) DO UPDATE SET hash = excluded.hash`, subject, hash)
	return err
}

func (s *Store) LocalPassword(ctx context.Context, subject string) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx, `SELECT hash FROM local_passwords WHERE subject = ?`, subject).Scan(&h)
	return h, notFound(err)
}

// --- Roles ------------------------------------------------------------------

func (s *Store) GrantRole(ctx context.Context, userID int64, r catalog.Role, by int64) error {
	if !r.Valid() {
		return fmt.Errorf("unknown role %q", r)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO roles (user_id, role, granted_by, granted_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, role) DO NOTHING`, userID, string(r), by, time.Now().Unix())
	return err
}

func (s *Store) RevokeRole(ctx context.Context, userID int64, r catalog.Role) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM roles WHERE user_id = ? AND role = ?`, userID, string(r))
	return err
}

func (s *Store) Roles(ctx context.Context, userID int64) ([]catalog.Role, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT role FROM roles WHERE user_id = ? ORDER BY role`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.Role
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, catalog.Role(r))
	}
	return out, rows.Err()
}

// --- Sessions ---------------------------------------------------------------

// CreateSession also drops the sessions that had ended by then: nothing else would.
func (s *Store) CreateSession(ctx context.Context, se catalog.Session) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, unix(se.CreatedAt)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, created_at, expires_at, pending) VALUES (?, ?, ?, ?, ?)`,
		se.TokenHash, se.UserID, unix(se.CreatedAt), unix(se.ExpiresAt), b2i(se.Pending))
	return err
}

func (s *Store) Session(ctx context.Context, tokenHash string, now time.Time) (catalog.Session, error) {
	var se catalog.Session
	var c, e, pending int64
	err := s.db.QueryRowContext(ctx, `SELECT token_hash, user_id, created_at, expires_at, pending FROM sessions WHERE token_hash = ? AND expires_at > ?`,
		tokenHash, now.Unix()).Scan(&se.TokenHash, &se.UserID, &c, &e, &pending)
	if err != nil {
		return catalog.Session{}, notFound(err)
	}
	se.CreatedAt, se.ExpiresAt, se.Pending = fromUnix(c), fromUnix(e), pending != 0
	return se, nil
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// oneRow turns an update that changed no row into ErrNotFound.
func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return catalog.ErrNotFound
	}
	return nil
}

// --- 2-step verification ------------------------------------------------------

func (s *Store) TwoStep(ctx context.Context, userID int64) (catalog.TwoStep, error) {
	t := catalog.TwoStep{UserID: userID}
	var c, conf int64
	err := s.db.QueryRowContext(ctx, `SELECT secret, created_at, confirmed_at, last_step,
		(SELECT COUNT(*) FROM recovery_codes r WHERE r.user_id = t.user_id) FROM two_step t WHERE user_id = ?`, userID).
		Scan(&t.Secret, &c, &conf, &t.LastStep, &t.RecoveryLeft)
	if err != nil {
		return catalog.TwoStep{}, notFound(err)
	}
	t.CreatedAt, t.ConfirmedAt = fromUnix(c), fromUnix(conf)
	return t, nil
}

func (s *Store) BeginTwoStep(ctx context.Context, userID int64, secret string, now time.Time) (catalog.TwoStep, error) {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO two_step (user_id, secret, created_at) VALUES (?, ?, ?) ON CONFLICT (user_id) DO NOTHING`,
		userID, secret, unix(now)); err != nil {
		return catalog.TwoStep{}, err
	}
	return s.TwoStep(ctx, userID)
}

func (s *Store) ConfirmTwoStep(ctx context.Context, userID, step int64, recoveryHashes []string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE two_step SET confirmed_at = ?, last_step = ? WHERE user_id = ? AND confirmed_at = 0`, unix(now), step, userID)
	if err := oneRow(res, err); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, h := range recoveryHashes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)`, userID, h); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) UseTwoStepCode(ctx context.Context, userID, step int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE two_step SET last_step = ? WHERE user_id = ? AND confirmed_at > 0 AND last_step < ?`, step, userID, step)
	return found(oneRow(res, err))
}

func (s *Store) UseRecoveryCode(ctx context.Context, userID int64, hash string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ? AND code_hash = ?`, userID, hash)
	return found(oneRow(res, err))
}

// found turns oneRow's answer into a yes or no.
func found(err error) (bool, error) {
	if errors.Is(err, catalog.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) DeleteTwoStep(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM two_step WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) PutLoginState(ctx context.Context, ls catalog.LoginState) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO login_states (state, provider, nonce, verifier, return_to, link_user_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ls.State, ls.Provider, ls.Nonce, ls.Verifier, ls.ReturnTo, ls.LinkUserID, unix(ls.CreatedAt))
	return err
}

// TakeLoginState returns and deletes the state, refusing one created before
// notBefore. Stale states are swept on the way.
func (s *Store) TakeLoginState(ctx context.Context, state string, notBefore time.Time) (catalog.LoginState, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return catalog.LoginState{}, err
	}
	defer tx.Rollback()
	var ls catalog.LoginState
	var created int64
	err = tx.QueryRowContext(ctx, `SELECT state, provider, nonce, verifier, return_to, link_user_id, created_at FROM login_states WHERE state = ?`, state).
		Scan(&ls.State, &ls.Provider, &ls.Nonce, &ls.Verifier, &ls.ReturnTo, &ls.LinkUserID, &created)
	if err != nil {
		return catalog.LoginState{}, notFound(err)
	}
	ls.CreatedAt = fromUnix(created)
	if _, err := tx.ExecContext(ctx, `DELETE FROM login_states WHERE state = ? OR created_at < ?`, state, notBefore.Unix()); err != nil {
		return catalog.LoginState{}, err
	}
	if err := tx.Commit(); err != nil {
		return catalog.LoginState{}, err
	}
	if ls.CreatedAt.Before(notBefore) {
		return catalog.LoginState{}, catalog.ErrNotFound
	}
	return ls, nil
}

// --- Catalogue --------------------------------------------------------------

// Use the same publication history as EverPublished. Returning an approved
// project to drafts or withdrawing a release does not use up a slot.
const countUnpublished = `SELECT COUNT(*) FROM project_owners o WHERE o.user_id = ?
	AND NOT EXISTS (SELECT 1 FROM releases r WHERE r.project_id = o.project_id AND r.published_at > 0)`

func (s *Store) UnpublishedCount(ctx context.Context, ownerID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, countUnpublished, ownerID).Scan(&n)
	return n, err
}

func (s *Store) CreateLimitedDraft(ctx context.Context, p catalog.Project, ownerID int64, limit int) error {
	if p.State != catalog.StateDraft || limit <= 0 {
		return catalog.ErrDraftLimit
	}
	return s.createProject(ctx, p, []int64{ownerID}, limit)
}

func (s *Store) CreateProject(ctx context.Context, p catalog.Project, ownerIDs []int64) error {
	return s.createProject(ctx, p, ownerIDs, 0)
}

func (s *Store) createProject(ctx context.Context, p catalog.Project, ownerIDs []int64, limit int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if limit > 0 {
		// Serialize simultaneous submissions for the last slot. This takes a row
		// lock on PostgreSQL and a write lock on SQLite before reading the count.
		if _, err := tx.ExecContext(ctx, `UPDATE users SET created_at = created_at WHERE id = ?`, ownerIDs[0]); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, countUnpublished, ownerIDs[0]).Scan(&n); err != nil {
			return err
		}
		if n >= limit {
			return catalog.ErrDraftLimit
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO projects (id, kind, name, name_key, author, summary, description, license, source_url, issues_url, discord_url, repo, forge_repo, discovery, external_url, state, archive_reason, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, string(p.Kind), p.Name, catalog.NameKey(p.Name), p.Author, p.Summary, p.Description, p.License, p.SourceURL, p.IssuesURL, p.DiscordURL, p.Repo, p.ForgeRepo,
		b2i(p.Discovery), p.ExternalURL, string(p.State), p.ArchiveReason, unix(p.CreatedAt), unix(p.UpdatedAt))
	if s.d.IsUnique(err) {
		// The database names one failed constraint and need not pick the id's: a
		// taken id wins, so "this project exists already" stays ErrConflict. Ask
		// outside the transaction: PostgreSQL refuses every statement in a
		// transaction after an error.
		tx.Rollback()
		var n int
		if strings.Contains(err.Error(), "name_key") &&
			s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE id = ?`, p.ID).Scan(&n) == nil && n == 0 {
			return catalog.ErrNameTaken
		}
		return catalog.ErrConflict
	}
	if err != nil {
		return err
	}
	for _, c := range p.Categories {
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_categories (project_id, category) VALUES (?, ?) ON CONFLICT DO NOTHING`, p.ID, c); err != nil {
			return err
		}
	}
	for _, o := range ownerIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_owners (project_id, user_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, p.ID, o); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const projectCols = `p.id, p.kind, p.name, p.author, p.summary, p.description, p.license, p.source_url, p.issues_url, p.discord_url, p.repo, p.forge_repo, p.icon, p.discovery, p.external_url, p.state,p.archive_reason, p.created_at, p.updated_at,
	(SELECT CAST(COALESCE(SUM(d.count), 0) AS BIGINT) FROM download_counts d JOIN releases r ON r.id = d.release_id WHERE r.project_id = p.id) AS downloads`

func scanProject(sc interface{ Scan(...any) error }) (catalog.Project, error) {
	var p catalog.Project
	var kind, state string
	var c, u, disc int64
	err := sc.Scan(&p.ID, &kind, &p.Name, &p.Author, &p.Summary, &p.Description, &p.License, &p.SourceURL, &p.IssuesURL, &p.DiscordURL, &p.Repo, &p.ForgeRepo, &p.Icon, &disc, &p.ExternalURL, &state, &p.ArchiveReason, &c, &u, &p.Downloads)
	p.Discovery = disc != 0
	p.Kind, p.State, p.CreatedAt, p.UpdatedAt = catalog.Kind(kind), catalog.ProjectState(state), fromUnix(c), fromUnix(u)
	return p, err
}

func (s *Store) UpdateProject(ctx context.Context, p catalog.Project) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE projects SET name = ?, name_key = ?, author = ?, summary = ?, description = ?, license = ?, source_url = ?, issues_url = ?, discord_url = ?,
		external_url = ?, state = ?, archive_reason = ? WHERE id = ?`,
		p.Name, catalog.NameKey(p.Name), p.Author, p.Summary, p.Description, p.License, p.SourceURL, p.IssuesURL, p.DiscordURL, p.ExternalURL, string(p.State), p.ArchiveReason, p.ID)
	if s.d.IsUnique(err) {
		return catalog.ErrNameTaken
	}
	if err := oneRow(res, err); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_categories WHERE project_id = ?`, p.ID); err != nil {
		return err
	}
	for _, cat := range p.Categories {
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_categories (project_id, category) VALUES (?, ?) ON CONFLICT DO NOTHING`, p.ID, cat); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) SetBanned(ctx context.Context, userID int64, banned bool) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE users SET banned = ? WHERE id = ?`, b2i(banned), userID))
}

func (s *Store) AddProjectOwner(ctx context.Context, projectID string, userID int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM projects WHERE id = ?) + (SELECT COUNT(*) FROM users WHERE id = ?)`, projectID, userID).Scan(&n); err != nil {
		return err
	}
	if n != 2 {
		return catalog.ErrNotFound
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO project_owners (project_id, user_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, projectID, userID)
	return err
}

func (s *Store) RemoveProjectOwner(ctx context.Context, projectID string, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM project_owners WHERE project_id = ?`, projectID).Scan(&n); err != nil {
		return err
	}
	if n <= 1 {
		return catalog.ErrConflict
	}
	if err := oneRow(tx.ExecContext(ctx, `DELETE FROM project_owners WHERE project_id = ? AND user_id = ?`, projectID, userID)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ProjectAvailable(ctx context.Context, id, name string) (idFree, nameFree bool, err error) {
	var n int
	idFree, nameFree = true, true
	if id != "" {
		if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE id = ?`, id).Scan(&n); err != nil {
			return false, false, err
		}
		idFree = n == 0
	}
	if key := catalog.NameKey(name); key != "" {
		if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE name_key = ?`, key).Scan(&n); err != nil {
			return false, false, err
		}
		nameFree = n == 0
	}
	return idFree, nameFree, nil
}

func (s *Store) SetProjectRepo(ctx context.Context, id, repo string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET repo = ? WHERE id = ?`, repo, id)
	return oneRow(res, err)
}

func (s *Store) SetProjectIcon(ctx context.Context, id, sha256 string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET icon = ? WHERE id = ?`, sha256, id)
	return oneRow(res, err)
}

func (s *Store) MirrorProject(ctx context.Context, id, repo, forgeRepo string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET repo = ?, forge_repo = ?, discovery = 0 WHERE id = ?`, repo, forgeRepo, id)
	return oneRow(res, err)
}

func (s *Store) SetProjectHook(ctx context.Context, h catalog.ProjectHook) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO project_hooks (project_id, secret, created_by, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (project_id) DO UPDATE SET secret = excluded.secret, created_by = excluded.created_by, created_at = excluded.created_at`,
		h.ProjectID, h.Secret, h.CreatedBy, unix(h.CreatedAt))
	return err
}

func (s *Store) ProjectHook(ctx context.Context, projectID string) (catalog.ProjectHook, error) {
	h := catalog.ProjectHook{ProjectID: projectID}
	var c int64
	err := s.db.QueryRowContext(ctx, `SELECT secret, created_by, created_at FROM project_hooks WHERE project_id = ?`, projectID).Scan(&h.Secret, &h.CreatedBy, &c)
	if err != nil {
		return catalog.ProjectHook{}, notFound(err)
	}
	h.CreatedAt = fromUnix(c)
	return h, nil
}

func (s *Store) DeleteProjectHook(ctx context.Context, projectID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM project_hooks WHERE project_id = ?`, projectID)
	return err
}

func (s *Store) Project(ctx context.Context, id string) (catalog.Project, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx, `SELECT `+projectCols+` FROM projects p WHERE p.id = ?`, id))
	if err != nil {
		return catalog.Project{}, notFound(err)
	}
	ps := []catalog.Project{p}
	if err := s.fillProjects(ctx, ps); err != nil {
		return catalog.Project{}, err
	}
	return ps[0], nil
}

// fillProjects loads categories and owners.
func (s *Store) fillProjects(ctx context.Context, ps []catalog.Project) error {
	for i := range ps {
		rows, err := s.db.QueryContext(ctx, `SELECT category FROM project_categories WHERE project_id = ? ORDER BY category`, ps[i].ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return err
			}
			ps[i].Categories = append(ps[i].Categories, c)
		}
		rows.Close()
		rows, err = s.db.QueryContext(ctx, `SELECT u.id, u.display_name, u.email, u.created_at, u.banned, u.handle FROM users u
			JOIN project_owners o ON o.user_id = u.id WHERE o.project_id = ? ORDER BY u.id`, ps[i].ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var u catalog.User
			var c int64
			var b int
			if err := rows.Scan(&u.ID, &u.DisplayName, &u.Email, &c, &b, &u.Handle); err != nil {
				rows.Close()
				return err
			}
			u.CreatedAt, u.Banned = fromUnix(c), b != 0
			ps[i].Owners = append(ps[i].Owners, u)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	return nil
}

func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + strings.ToLower(r.Replace(s)) + "%"
}

func (s *Store) Categories(ctx context.Context) ([]catalog.CategoryCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.category, COUNT(*) FROM project_categories c JOIN projects p ON p.id = c.project_id
		WHERE p.state IN ('listed', 'archived') AND p.discovery = 0 AND NOT EXISTS (SELECT 1 FROM native_components nc WHERE nc.project_id=p.id) GROUP BY c.category ORDER BY COUNT(*) DESC, c.category`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.CategoryCount
	for rows.Next() {
		var c catalog.CategoryCount
		if err := rows.Scan(&c.Name, &c.N); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) SearchProjects(ctx context.Context, q catalog.SearchQuery) ([]catalog.Project, int, error) {
	var where []string
	var args []any
	if q.ExcludeArchivedAddons || q.Channel != "" || q.APIVersion > 0 {
		where = append(where, `NOT (p.kind = 'addon' AND p.state = 'archived')`)
	}
	if !q.IncludeHidden {
		where = append(where, `NOT EXISTS (SELECT 1 FROM native_components nc WHERE nc.project_id=p.id)`)
		where = append(where, `p.state IN ('listed', 'archived')`)
		if !q.IncludeDiscovery && q.Kind != catalog.KindNative {
			where = append(where, `p.discovery = 0`)
		}
	}
	if t := strings.TrimSpace(q.Text); t != "" {
		pat := likeEscape(t)
		where = append(where, `(LOWER(p.name) LIKE ? ESCAPE '\' OR LOWER(p.author) LIKE ? ESCAPE '\' OR LOWER(p.summary) LIKE ? ESCAPE '\' OR LOWER(p.id) LIKE ? ESCAPE '\'
			OR EXISTS (SELECT 1 FROM project_categories c WHERE c.project_id = p.id AND LOWER(c.category) LIKE ? ESCAPE '\')
			OR EXISTS (SELECT 1 FROM project_owners o JOIN users u ON u.id = o.user_id WHERE o.project_id = p.id AND LOWER(u.display_name) LIKE ? ESCAPE '\'))`)
		args = append(args, pat, pat, pat, pat, pat, pat)
	}
	if q.ExcludeClientData {
		where = append(where, `p.kind <> 'client-data'`)
	}
	if q.Kind != "" {
		where = append(where, `p.kind = ?`)
		args = append(args, string(q.Kind))
	}
	if q.Category != "" {
		where = append(where, `EXISTS (SELECT 1 FROM project_categories c WHERE c.project_id = p.id AND c.category = ?)`)
		args = append(args, q.Category)
	}
	if q.Channel != "" {
		where = append(where, `EXISTS (SELECT 1 FROM releases r WHERE r.project_id = p.id AND r.state = 'published' AND r.channel = ?)`)
		args = append(args, string(q.Channel))
	}
	if q.APIVersion != 0 {
		match := `p.kind = 'plugin' OR (',' || r.api_versions || ',') LIKE ?`
		args = append(args, "%,"+strconv.Itoa(q.APIVersion)+",%")
		if q.NativeBuild > 0 {
			match += ` OR (p.kind IN ('native','client-data') AND r.client_build = ?)`
			args = append(args, q.NativeBuild)
		}
		where = append(where, `EXISTS (SELECT 1 FROM releases r WHERE r.project_id = p.id AND r.state = 'published' AND (`+match+`))`)
	}
	if q.OwnerID != 0 {
		where = append(where, `EXISTS (SELECT 1 FROM project_owners o WHERE o.project_id = p.id AND o.user_id = ?)`)
		args = append(args, q.OwnerID)
	}
	if q.Author != "" {
		where = append(where, `LOWER(p.author) = LOWER(?)`)
		args = append(args, q.Author)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects p`+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := `p.updated_at DESC, p.id`
	switch q.Sort {
	case catalog.SortName:
		order = `LOWER(p.name), p.id`
	case catalog.SortDownloads:
		order = `downloads DESC, p.id`
	case catalog.SortNew:
		order = `p.created_at DESC, p.id`
	case catalog.SortAuthor:
		order = `CASE WHEN p.author = '' THEN 1 ELSE 0 END, LOWER(p.author), LOWER(p.name), p.id`
	case catalog.SortRelevance:
		if t := strings.TrimSpace(q.Text); t != "" {
			pat := likeEscape(t)
			order = `CASE WHEN LOWER(p.name) = ? THEN 0 WHEN LOWER(p.name) LIKE ? ESCAPE '\' THEN 1 WHEN LOWER(p.name) LIKE ? ESCAPE '\' THEN 2 ELSE 3 END, downloads DESC, LOWER(p.name), p.id`
			args = append(args, strings.ToLower(t), pat[1:], pat)
		}
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectCols+` FROM projects p`+cond+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		append(args, limit, max(q.Offset, 0))...)
	if err != nil {
		return nil, 0, err
	}
	var out []catalog.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	return out, total, s.fillProjects(ctx, out)
}

func joinInts(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

func splitInts(s string) []int {
	if s == "" {
		return nil
	}
	var out []int
	for _, p := range strings.Split(s, ",") {
		if n, err := strconv.Atoi(p); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// touchRelease checks the project in the same transaction as the release.
// An archive can race an upload, a moderator's approval or a slow virus scan.
// Only a publication advances the project's update date.
func touchRelease(ctx context.Context, tx *txn, project string, at time.Time) error {
	err := oneRow(tx.ExecContext(ctx, `UPDATE projects SET updated_at = CASE WHEN updated_at > ? THEN updated_at ELSE ? END
        WHERE id = ? AND NOT (kind = 'addon' AND state = 'archived')`, unix(at), unix(at), project))
	if errors.Is(err, catalog.ErrNotFound) {
		return catalog.ErrArchived
	}
	return err
}

func (s *Store) CreateRelease(ctx context.Context, r catalog.Release) (catalog.Release, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return catalog.Release{}, err
	}
	defer tx.Rollback()
	var componentID any
	var upstream string
	if r.Upstream != nil {
		raw, err := json.Marshal(r.Upstream)
		if err != nil {
			return catalog.Release{}, err
		}
		componentID, upstream = r.ProjectID, string(raw)
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO releases (project_id, major, minor, patch, channel, api_versions, bezgelor, changelog,
		file_sha256, file_size, file_name, state, withdrawn_reason, hold_reason, key_id, signature, uploaded_by, upload_addr, source_url, created_at, published_at, client_build, folder_sha256, min_dred, upload_checks, upstream_component, upstream_package)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		r.ProjectID, r.Version.Major, r.Version.Minor, r.Version.Patch, string(r.Channel), joinInts(r.APIVersions), r.Bezgelor, r.Changelog,
		r.FileSHA256, r.FileSize, r.FileName, string(r.State), r.WithdrawnReason, r.HoldReason, r.KeyID, hex.EncodeToString(r.Signature), r.UploadedBy, r.UploadAddr, r.SourceURL, unix(r.CreatedAt), unix(r.PublishedAt), r.ClientBuild, r.FolderSHA256, r.MinDred, r.Checks, componentID, upstream).Scan(&r.ID)
	if s.d.IsUnique(err) {
		return catalog.Release{}, catalog.ErrConflict
	}
	if err != nil {
		return catalog.Release{}, err
	}
	for _, d := range r.Dependencies {
		if _, err := tx.ExecContext(ctx, `INSERT INTO release_dependencies (release_id, dep_project, dep_version, dep_type) VALUES (?, ?, ?, ?)`,
			r.ID, d.ProjectID, d.Version, string(d.Type)); err != nil {
			if s.d.IsUnique(err) {
				return catalog.Release{}, fmt.Errorf("dependency %s listed twice", d.ProjectID)
			}
			return catalog.Release{}, err
		}
	}
	for _, f := range r.Files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO release_files (release_id, name, sha256, size) VALUES (?, ?, ?, ?)`, r.ID, f.Name, f.SHA256, f.Size); err != nil {
			if s.d.IsUnique(err) {
				return catalog.Release{}, fmt.Errorf("file %s listed twice", f.Name)
			}
			return catalog.Release{}, err
		}
	}
	var published time.Time
	if r.State == catalog.ReleasePublished {
		published = r.PublishedAt
	}
	if err := touchRelease(ctx, tx, r.ProjectID, published); err != nil {
		return catalog.Release{}, err
	}
	return r, tx.Commit()
}

const releaseCols = `r.id, r.project_id, r.major, r.minor, r.patch, r.channel, r.api_versions, r.bezgelor, r.changelog, r.file_sha256, r.file_size, r.file_name,
	r.state, r.withdrawn_reason, r.hold_reason, r.key_id, r.signature, r.uploaded_by, r.upload_addr, r.source_url, r.created_at, r.published_at, r.client_build, r.folder_sha256, r.min_dred, r.upload_checks, r.upstream_package,
	(SELECT CAST(COALESCE(SUM(d.count), 0) AS BIGINT) FROM download_counts d WHERE d.release_id = r.id)`

func scanRelease(sc interface{ Scan(...any) error }) (catalog.Release, error) {
	var r catalog.Release
	var ch, api, st, sig, upstream string
	var c, p int64
	err := sc.Scan(&r.ID, &r.ProjectID, &r.Version.Major, &r.Version.Minor, &r.Version.Patch, &ch, &api, &r.Bezgelor, &r.Changelog,
		&r.FileSHA256, &r.FileSize, &r.FileName, &st, &r.WithdrawnReason, &r.HoldReason, &r.KeyID, &sig, &r.UploadedBy, &r.UploadAddr, &r.SourceURL, &c, &p, &r.ClientBuild, &r.FolderSHA256, &r.MinDred, &r.Checks, &upstream, &r.Downloads)
	if err == nil && upstream != "" {
		err = json.Unmarshal([]byte(upstream), &r.Upstream)
	}
	r.Channel, r.APIVersions, r.State, r.CreatedAt, r.PublishedAt = catalog.Channel(ch), splitInts(api), catalog.ReleaseState(st), fromUnix(c), fromUnix(p)
	r.Signature, _ = hex.DecodeString(sig)
	return r, err
}

func (s *Store) fillDeps(ctx context.Context, rs []catalog.Release) error {
	for i := range rs {
		rows, err := s.db.QueryContext(ctx, `SELECT dep_project, dep_version, dep_type FROM release_dependencies WHERE release_id = ? ORDER BY dep_project`, rs[i].ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d catalog.Dependency
			var t string
			if err := rows.Scan(&d.ProjectID, &d.Version, &t); err != nil {
				rows.Close()
				return err
			}
			d.Type = catalog.DepType(t)
			rs[i].Dependencies = append(rs[i].Dependencies, d)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if rs[i].ClientBuild == 0 && rs[i].FolderSHA256 == "" {
			continue // no files listed
		}
		frows, err := s.db.QueryContext(ctx, `SELECT name, sha256, size FROM release_files WHERE release_id = ? ORDER BY name`, rs[i].ID)
		if err != nil {
			return err
		}
		for frows.Next() {
			var f catalog.ReleaseFile
			if err := frows.Scan(&f.Name, &f.SHA256, &f.Size); err != nil {
				frows.Close()
				return err
			}
			rs[i].Files = append(rs[i].Files, f)
		}
		if err := frows.Err(); err != nil {
			frows.Close()
			return err
		}
		frows.Close()
	}
	return nil
}

func (s *Store) releasesWhere(ctx context.Context, where string, args ...any) ([]catalog.Release, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+releaseCols+` FROM releases r WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	var out []catalog.Release
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return out, nil
}

func (s *Store) ReleasesByFolder(ctx context.Context, sums []string) ([]catalog.Release, error) {
	if len(sums) == 0 {
		return nil, nil
	}
	args := make([]any, len(sums))
	for i, x := range sums {
		args[i] = x
	}
	return s.releasesWhere(ctx, `r.state = 'published' AND r.folder_sha256 IN (?`+strings.Repeat(", ?", len(sums)-1)+`) ORDER BY r.project_id, r.major, r.minor, r.patch`, args...)
}

func (s *Store) Unfingerprinted(ctx context.Context, limit int) ([]catalog.Release, error) {
	return s.releasesWhere(ctx, `r.folder_sha256 = '' AND r.client_build = 0 AND r.state != 'deleted'
		AND r.project_id IN (SELECT id FROM projects WHERE kind = 'addon') ORDER BY r.id LIMIT ?`, limit)
}

func (s *Store) SetFingerprint(ctx context.Context, releaseID int64, folderSHA256 string, files []catalog.ReleaseFile) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE releases SET folder_sha256 = ? WHERE id = ? AND folder_sha256 = ''`, folderSHA256, releaseID)
	if err := oneRow(res, err); err != nil {
		return err
	}
	for _, f := range files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO release_files (release_id, name, sha256, size) VALUES (?, ?, ?, ?)`, releaseID, f.Name, f.SHA256, f.Size); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) NativeBuild(ctx context.Context, projectID string) (catalog.NativeBuild, error) {
	nb := catalog.NativeBuild{ProjectID: projectID}
	var files string
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT recipe, client_build, files, updated_by, updated_at FROM native_builds WHERE project_id = ?`, projectID).
		Scan(&nb.Recipe, &nb.ClientBuild, &files, &nb.UpdatedBy, &at)
	if err != nil {
		return nb, notFound(err)
	}
	nb.UpdatedAt = fromUnix(at)
	for _, line := range strings.Split(files, "\n") {
		if from, to, ok := strings.Cut(line, " -> "); ok {
			nb.Files = append(nb.Files, catalog.NativeFile{From: from, To: to})
		}
	}
	return nb, nil
}

func (s *Store) SetNativeBuild(ctx context.Context, nb catalog.NativeBuild) error {
	lines := make([]string, len(nb.Files))
	for i, f := range nb.Files {
		lines[i] = f.From + " -> " + f.To
	}
	files := strings.Join(lines, "\n")
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE id = ?`, nb.ProjectID).Scan(&n); err != nil {
		return err
	} else if n == 0 {
		return catalog.ErrNotFound
	}
	res, err := s.db.ExecContext(ctx, `UPDATE native_builds SET recipe = ?, client_build = ?, files = ?, updated_by = ?, updated_at = ? WHERE project_id = ?`,
		nb.Recipe, nb.ClientBuild, files, nb.UpdatedBy, unix(nb.UpdatedAt), nb.ProjectID)
	if err != nil {
		return err
	}
	if k, _ := res.RowsAffected(); k > 0 {
		return nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO native_builds (project_id, recipe, client_build, files, updated_by, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		nb.ProjectID, nb.Recipe, nb.ClientBuild, files, nb.UpdatedBy, unix(nb.UpdatedAt))
	return err
}

func (s *Store) EverPublished(ctx context.Context, projectID string) (bool, error) {
	var published bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM releases WHERE project_id = ? AND published_at > 0)`, projectID).Scan(&published)
	return published, err
}

func (s *Store) Releases(ctx context.Context, projectID string, publishedOnly bool) ([]catalog.Release, error) {
	q := `SELECT ` + releaseCols + ` FROM releases r WHERE r.project_id = ?`
	if publishedOnly {
		q += ` AND r.state = 'published'`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY r.major DESC, r.minor DESC, r.patch DESC`, projectID)
	if err != nil {
		return nil, err
	}
	var out []catalog.Release
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return out, s.fillDeps(ctx, out)
}

func (s *Store) LatestVersions(ctx context.Context, projectIDs []string) (map[string]map[catalog.Channel]catalog.Version, error) {
	out := map[string]map[catalog.Channel]catalog.Version{}
	if len(projectIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(projectIDs))
	for i, id := range projectIDs {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT project_id, channel, major, minor, patch FROM releases
		WHERE state = 'published' AND project_id IN (?`+strings.Repeat(", ?", len(projectIDs)-1)+`)
		ORDER BY major DESC, minor DESC, patch DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, ch string
		var v catalog.Version
		if err := rows.Scan(&id, &ch, &v.Major, &v.Minor, &v.Patch); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[catalog.Channel]catalog.Version{}
		}
		if _, ok := out[id][catalog.Channel(ch)]; !ok {
			out[id][catalog.Channel(ch)] = v
		}
	}
	return out, rows.Err()
}

func (s *Store) Release(ctx context.Context, projectID string, v catalog.Version) (catalog.Release, error) {
	r, err := scanRelease(s.db.QueryRowContext(ctx, `SELECT `+releaseCols+` FROM releases r WHERE r.project_id = ? AND r.major = ? AND r.minor = ? AND r.patch = ?`,
		projectID, v.Major, v.Minor, v.Patch))
	if err != nil {
		return catalog.Release{}, notFound(err)
	}
	rs := []catalog.Release{r}
	return rs[0], s.fillDeps(ctx, rs)
}

func (s *Store) ReleasesInState(ctx context.Context, state catalog.ReleaseState, limit, offset int) ([]catalog.Release, int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM releases WHERE state = ?`, string(state)).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit == 0 {
		return nil, total, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+releaseCols+` FROM releases r WHERE r.state = ? ORDER BY r.created_at, r.id LIMIT ? OFFSET ?`, string(state), limit, offset)
	if err != nil {
		return nil, 0, err
	}
	var out []catalog.Release
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	return out, total, s.fillDeps(ctx, out)
}

func (s *Store) ApproveRelease(ctx context.Context, id int64, at time.Time, keyID string, sig []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var project string
	if err := tx.QueryRowContext(ctx, `SELECT project_id FROM releases WHERE id = ? AND state = 'held'`, id).Scan(&project); err != nil {
		return notFound(err)
	}
	// Queue the private confirmation only if this decision actually publishes the release.
	if err := oneRow(tx.ExecContext(ctx, `UPDATE releases SET state = 'published', published_at = ?, key_id = ?, signature = ?,
		approval_alert_pending = 1 WHERE id = ? AND state = 'held'`, unix(at), keyID, hex.EncodeToString(sig), id)); err != nil {
		return err
	}
	if err := touchRelease(ctx, tx, project, at); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetSignature(ctx context.Context, releaseID int64, sha256, keyID string, sig []byte) error {
	res, err := s.db.ExecContext(ctx, `UPDATE releases SET key_id = ?, signature = ? WHERE id = ? AND state = 'published' AND file_sha256 = ?`, keyID, hex.EncodeToString(sig), releaseID, sha256)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, catalog.ErrNotFound)
	}
	return nil
}

func (s *Store) FinishCheck(ctx context.Context, id int64, to catalog.ReleaseState, holdReason string, checks catalog.UploadChecks, at time.Time, keyID string, sig []byte) error {
	if to != catalog.ReleasePublished && to != catalog.ReleaseHeld {
		return errors.New("a checked release is published or held")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var project string
	if err := tx.QueryRowContext(ctx, `SELECT project_id FROM releases WHERE id = ? AND state = 'checking'`, id).Scan(&project); err != nil {
		return notFound(err)
	}
	if to == catalog.ReleaseHeld {
		if _, err := tx.ExecContext(ctx, `UPDATE releases SET state = 'held', hold_reason = ?, upload_checks = ? WHERE id = ?`, holdReason, checks, id); err != nil {
			return err
		}
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE releases SET state = 'published', hold_reason = '', published_at = ?, key_id = ?, signature = ?, upload_checks = ? WHERE id = ?`, unix(at), keyID, hex.EncodeToString(sig), checks, id); err != nil {
		return err
	}
	if err := touchRelease(ctx, tx, project, at); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetReleaseState(ctx context.Context, id int64, from, to catalog.ReleaseState, reason string, at time.Time) error {
	// Compare and change in one statement. Concurrent withdrawals must not
	// replace the first public reason or notify dependent projects twice.
	switch to {
	case catalog.ReleasePublished:
		return errors.New("a release is published with ApproveRelease, which signs it")
	case catalog.ReleaseWithdrawn:
		return oneRow(s.db.ExecContext(ctx, `UPDATE releases SET state = ?, withdrawn_reason = ? WHERE id = ? AND state = ?`, string(to), reason, id, string(from)))
	default:
		return oneRow(s.db.ExecContext(ctx, `UPDATE releases SET state = ? WHERE id = ? AND state = ?`, string(to), id, string(from)))
	}
}

func (s *Store) DependentReleases(ctx context.Context, projectID string, v catalog.Version) ([]catalog.Release, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.project_id, r.major, r.minor, r.patch, r.uploaded_by FROM release_dependencies d JOIN releases r ON r.id = d.release_id
		WHERE d.dep_project = ? AND d.dep_version = ? AND d.dep_type != 'incompatible' AND r.state = 'published' AND r.project_id != ?
		ORDER BY r.project_id, r.major, r.minor, r.patch`, projectID, v.String(), projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.Release
	for rows.Next() {
		var r catalog.Release
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Version.Major, &r.Version.Minor, &r.Version.Patch, &r.UploadedBy); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRelease(ctx context.Context, id int64, reason string) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE releases SET state = 'deleted', withdrawn_reason = ? WHERE id = ? AND state != 'deleted'`, reason, id))
}

func (s *Store) FileInUse(ctx context.Context, sha256 string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM releases WHERE file_sha256 = ? AND state != 'deleted'`, sha256).Scan(&n)
	return n > 0, err
}

func (s *Store) FileDeleted(ctx context.Context, sha256 string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM releases WHERE file_sha256 = ? AND state = 'deleted'`, sha256).Scan(&n)
	return n > 0, err
}

func (s *Store) PublishedBy(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM releases WHERE uploaded_by = ? AND state = 'published'`, userID).Scan(&n)
	return n, err
}

func (s *Store) UploadAddrSeen(ctx context.Context, userID int64, addr string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM releases WHERE uploaded_by = ? AND upload_addr = ?`, userID, addr).Scan(&n)
	return n > 0, err
}

func (s *Store) AcceptTerms(ctx context.Context, userID int64, version string, at time.Time) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE users SET terms_version = ?, terms_at = ? WHERE id = ?`, version, unix(at), userID))
}

func (s *Store) TermsAccepted(ctx context.Context, userID int64) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT terms_version FROM users WHERE id = ?`, userID).Scan(&v)
	return v, notFound(err)
}

func (s *Store) CreateReport(ctx context.Context, r catalog.Report) (catalog.Report, error) {
	err := s.db.QueryRowContext(ctx, `INSERT INTO reports (project_id, version, kind, detail, claimant, contact, reporter_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		r.ProjectID, r.Version, string(r.Kind), r.Detail, r.Claimant, r.Contact, r.ReporterID, unix(r.CreatedAt)).Scan(&r.ID)
	return r, err
}

func (s *Store) OpenReports(ctx context.Context, limit, offset int) ([]catalog.Report, int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM reports WHERE resolved_at = 0`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_id, version, kind, detail, claimant, contact, reporter_id, created_at, resolution, resolved_by, resolved_at
		FROM reports WHERE resolved_at = 0 ORDER BY created_at, id LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []catalog.Report
	for rows.Next() {
		var r catalog.Report
		var kind string
		var c, ra int64
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Version, &kind, &r.Detail, &r.Claimant, &r.Contact, &r.ReporterID, &c, &r.Resolution, &r.ResolvedBy, &ra); err != nil {
			return nil, 0, err
		}
		r.Kind, r.CreatedAt, r.ResolvedAt = catalog.ReportKind(kind), fromUnix(c), fromUnix(ra)
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (s *Store) ResolveReport(ctx context.Context, id, by int64, resolution string, at time.Time) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE reports SET resolution = ?, resolved_by = ?, resolved_at = ? WHERE id = ? AND resolved_at = 0`, resolution, by, unix(at), id))
}

func (s *Store) SetProjectState(ctx context.Context, id string, state catalog.ProjectState) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE projects SET state = ?, archive_reason = '' WHERE id = ?`, string(state), id))
}

func (s *Store) CreateProjectToken(ctx context.Context, t catalog.ProjectToken, hash string) (catalog.ProjectToken, error) {
	err := s.db.QueryRowContext(ctx, `INSERT INTO project_tokens (project_id, name, token_hash, created_by, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		t.ProjectID, t.Name, hash, t.CreatedBy, unix(t.CreatedAt)).Scan(&t.ID)
	return t, err
}

func (s *Store) ProjectTokens(ctx context.Context, projectID string) ([]catalog.ProjectToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_id, name, created_by, created_at, last_used_at, revoked_at FROM project_tokens WHERE project_id = ? ORDER BY id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.ProjectToken
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func scanToken(sc interface{ Scan(...any) error }) (catalog.ProjectToken, error) {
	var t catalog.ProjectToken
	var c, l, r int64
	err := sc.Scan(&t.ID, &t.ProjectID, &t.Name, &t.CreatedBy, &c, &l, &r)
	t.CreatedAt, t.LastUsedAt, t.RevokedAt = fromUnix(c), fromUnix(l), fromUnix(r)
	return t, err
}

func (s *Store) RevokeProjectToken(ctx context.Context, projectID string, id int64, at time.Time) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE project_tokens SET revoked_at = ? WHERE id = ? AND project_id = ? AND revoked_at = 0`, unix(at), id, projectID))
}

func (s *Store) ProjectTokenByHash(ctx context.Context, hash string, at time.Time) (catalog.ProjectToken, error) {
	t, err := scanToken(s.db.QueryRowContext(ctx, `SELECT id, project_id, name, created_by, created_at, last_used_at, revoked_at FROM project_tokens WHERE token_hash = ? AND revoked_at = 0`, hash))
	if err != nil {
		return catalog.ProjectToken{}, notFound(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE project_tokens SET last_used_at = ? WHERE id = ?`, unix(at), t.ID); err != nil {
		return catalog.ProjectToken{}, err
	}
	t.LastUsedAt = at
	return t, nil
}

func (s *Store) Dependents(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT r.project_id FROM release_dependencies d JOIN releases r ON r.id = d.release_id
		JOIN projects p ON p.id = r.project_id
		WHERE d.dep_project = ? AND d.dep_type != 'incompatible' AND r.state = 'published' AND p.state IN ('listed', 'archived') ORDER BY r.project_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) CountDownload(ctx context.Context, releaseID int64, day time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO download_counts (release_id, day, count) VALUES (?, ?, 1)
		ON CONFLICT (release_id, day) DO UPDATE SET count = download_counts.count + 1`, releaseID, day.UTC().Format("2006-01-02"))
	return err
}

// --- Audit log --------------------------------------------------------------

// Keep the events and releases themselves. Some addresses carry a prefix
// identifying a webhook or upload token, so clear the entire field.
func (s *Store) ExpireAddresses(ctx context.Context, now time.Time) error {
	cutoff := unix(now.Add(-90 * 24 * time.Hour))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE audit_log SET addr = '' WHERE at <= ? AND addr <> ''`, cutoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE releases SET upload_addr = '' WHERE created_at <= ? AND upload_addr <> ''`, cutoff); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Audit(ctx context.Context, e catalog.AuditEntry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit_log (at, actor_id, action, target, detail, addr) VALUES (?, ?, ?, ?, ?, ?)`,
		unix(e.At), e.ActorID, e.Action, e.Target, e.Detail, e.Addr)
	return err
}

func (s *Store) AuditLog(ctx context.Context, limit, offset int) ([]catalog.AuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, actor_id, action, target, detail, addr FROM audit_log ORDER BY at DESC, id DESC LIMIT ? OFFSET ?`, limit, max(offset, 0))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.AuditEntry
	for rows.Next() {
		var e catalog.AuditEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.ActorID, &e.Action, &e.Target, &e.Detail, &e.Addr); err != nil {
			return nil, err
		}
		e.At = fromUnix(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Builds -----------------------------------------------------------------

const buildCols = `id, project_id, tag, commit_sha, version, actor_id, state, message, run_id, source_sha256, log_sha256, release_id, created_at, finished_at`

func scanBuild(row interface{ Scan(...any) error }) (catalog.Build, error) {
	var b catalog.Build
	var state string
	var c, f int64
	err := row.Scan(&b.ID, &b.ProjectID, &b.Tag, &b.CommitSHA, &b.Version, &b.ActorID, &state, &b.Message, &b.RunID, &b.SourceSHA256, &b.LogSHA256, &b.ReleaseID, &c, &f)
	b.State, b.CreatedAt, b.FinishedAt = catalog.BuildState(state), fromUnix(c), fromUnix(f)
	return b, notFound(err)
}

func (s *Store) CreateBuild(ctx context.Context, b catalog.Build, tokenHash string) (catalog.Build, error) {
	err := s.db.QueryRowContext(ctx, `INSERT INTO builds (project_id, tag, commit_sha, version, actor_id, token_hash, state, message, run_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		b.ProjectID, b.Tag, b.CommitSHA, b.Version, b.ActorID, tokenHash, string(b.State), b.Message, b.RunID, unix(b.CreatedAt)).Scan(&b.ID)
	if s.d.IsUnique(err) {
		return catalog.Build{}, catalog.ErrConflict
	}
	return b, err
}

// A nonzero ID pins a web retry to the same failed row and source. Check
// atomically so a double submit cannot supersede a running build.
func (s *Store) RestartBuild(ctx context.Context, b catalog.Build, tokenHash string) (catalog.Build, error) {
	out, err := scanBuild(s.db.QueryRowContext(ctx, `UPDATE builds SET commit_sha = ?, version = ?, actor_id = ?, token_hash = ?, state = ?, message = '', run_id = 0,
		source_sha256 = '', log_sha256 = '', failure_alert_at = 0, created_at = ?, finished_at = 0
		WHERE project_id = ? AND tag = ? AND state <> 'succeeded'
		AND (? OR (id = ? AND state = 'failed' AND commit_sha = ?)) RETURNING `+buildCols,
		b.CommitSHA, b.Version, b.ActorID, tokenHash, string(b.State), unix(b.CreatedAt), b.ProjectID, b.Tag, b.ID == 0, b.ID, b.CommitSHA))
	if errors.Is(err, catalog.ErrNotFound) {
		return catalog.Build{}, catalog.ErrConflict
	}
	return out, err
}

func (s *Store) Build(ctx context.Context, id int64) (catalog.Build, error) {
	return scanBuild(s.db.QueryRowContext(ctx, `SELECT `+buildCols+` FROM builds WHERE id = ?`, id))
}

func (s *Store) SwapBuildCredential(ctx context.Context, id int64, old, next string, notBefore time.Time) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE builds SET token_hash=? WHERE id=? AND token_hash=? AND state='queued' AND created_at>=?`, next, id, old, unix(notBefore)))
}

func (s *Store) BuildByToken(ctx context.Context, tokenHash string) (catalog.Build, error) {
	if tokenHash == "" {
		return catalog.Build{}, catalog.ErrNotFound
	}
	return scanBuild(s.db.QueryRowContext(ctx, `SELECT `+buildCols+` FROM builds WHERE token_hash = ?`, tokenHash))
}

func (s *Store) BuildByRelease(ctx context.Context, releaseID int64) (catalog.Build, error) {
	if releaseID == 0 {
		return catalog.Build{}, catalog.ErrNotFound
	}
	return scanBuild(s.db.QueryRowContext(ctx, `SELECT `+buildCols+` FROM builds WHERE release_id = ?`, releaseID))
}

func (s *Store) UpdateBuild(ctx context.Context, b catalog.Build) error {
	return oneRow(s.db.ExecContext(ctx, `UPDATE builds SET state = ?, message = ?, run_id = ?, source_sha256 = ?, log_sha256 = ?, release_id = ?, finished_at = ?
		WHERE id = ? AND state NOT IN ('succeeded', 'failed')`,
		string(b.State), b.Message, b.RunID, b.SourceSHA256, b.LogSHA256, b.ReleaseID, unix(b.FinishedAt), b.ID))
}

func (s *Store) Builds(ctx context.Context, projectID string, limit int) ([]catalog.Build, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+buildCols+` FROM builds WHERE project_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.Build
	for rows.Next() {
		b, err := scanBuild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// --- Screenshots ------------------------------------------------------------

func (s *Store) AddScreenshot(ctx context.Context, sc catalog.Screenshot) (catalog.Screenshot, error) {
	err := s.db.QueryRowContext(ctx, `INSERT INTO screenshots (project_id, sha256, ext, width, height, caption, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		sc.ProjectID, sc.SHA256, sc.Ext, sc.Width, sc.Height, sc.Caption, sc.CreatedBy, unix(sc.CreatedAt)).Scan(&sc.ID)
	return sc, err
}

func (s *Store) Screenshots(ctx context.Context, projectID string) ([]catalog.Screenshot, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_id, sha256, ext, width, height, caption, created_by, created_at FROM screenshots WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.Screenshot
	for rows.Next() {
		var sc catalog.Screenshot
		var c int64
		if err := rows.Scan(&sc.ID, &sc.ProjectID, &sc.SHA256, &sc.Ext, &sc.Width, &sc.Height, &sc.Caption, &sc.CreatedBy, &c); err != nil {
			return nil, err
		}
		sc.CreatedAt = fromUnix(c)
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (s *Store) DeleteScreenshot(ctx context.Context, projectID string, id int64) error {
	return oneRow(s.db.ExecContext(ctx, `DELETE FROM screenshots WHERE project_id = ? AND id = ?`, projectID, id))
}
