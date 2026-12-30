package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	"dred/internal/catalog"
)

func (s *Store) StartSync(ctx context.Context, userID int64, pairing string, expires int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO addon_sync(user_id,pairing,expires) VALUES (?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET pairing=excluded.pairing,expires=excluded.expires`, userID, pairing, expires)
	return err
}

func (s *Store) PairSync(ctx context.Context, pairing, device string, now int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var userID int64
	err = tx.QueryRowContext(ctx, `UPDATE addon_sync SET pairing=NULL WHERE pairing=? AND expires>?
 AND user_id IN (SELECT id FROM users WHERE banned=0) RETURNING user_id`, pairing, now).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.ErrNotFound
	}
	if err != nil {
		return err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sync_devices WHERE user_id=?", userID).Scan(&count); err != nil {
		return err
	}
	if count >= 16 {
		return catalog.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO sync_devices(user_id,token_hash) VALUES (?,?)", userID, device); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ForgetSync(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM addon_sync WHERE user_id=?", userID)
	return err
}

const syncUser = "(SELECT user_id FROM sync_devices JOIN users ON users.id=sync_devices.user_id WHERE token_hash=? AND banned=0)"

func (s *Store) ReadSync(ctx context.Context, device string) (int64, string, error) {
	var rev int64
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT revision,addons FROM addon_sync WHERE user_id="+syncUser, device).Scan(&rev, &data)
	if errors.Is(err, sql.ErrNoRows) {
		err = catalog.ErrNotFound
	}
	return rev, data, err
}

func (s *Store) WriteSync(ctx context.Context, device string, revision int64, addons string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE addon_sync SET revision=revision+1,addons=? WHERE revision=? AND user_id="+syncUser, addons, revision, device)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	if _, _, err = s.ReadSync(ctx, device); err != nil {
		return err
	}
	return catalog.ErrConflict
}
