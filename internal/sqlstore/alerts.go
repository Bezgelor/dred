package sqlstore

import (
	"context"
	"time"

	"dred/internal/catalog"
)

func (s *Store) PendingReviews(ctx context.Context) (int, error) {
	_, n, err := s.ReleasesInState(ctx, catalog.ReleaseHeld, 0, 0)
	return n, err
}

func (s *Store) ModerationAlerts(ctx context.Context, expiredBefore time.Time) (catalog.ModerationAlerts, error) {
	var a catalog.ModerationAlerts
	var oldest int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(review_alert_at),0) FROM releases WHERE state='held' AND review_alert_at>0`).Scan(&oldest); err != nil {
		return a, err
	}
	a.OldestAlert = fromUnix(oldest)
	var err error
	a.Reviews, err = s.releasesWhere(ctx, `r.state='held' AND r.review_alert_at=0 ORDER BY r.created_at, r.id LIMIT 5`)
	if err != nil {
		return a, err
	}
	a.Approvals, err = s.releasesWhere(ctx, `r.state='published' AND r.approval_alert_pending=1 ORDER BY r.published_at, r.id LIMIT 5`)
	if err != nil {
		return a, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+buildCols+` FROM builds WHERE failure_alert_at=0 AND
 (state='failed' OR (state IN ('queued','running') AND created_at<?)) ORDER BY created_at,id LIMIT 5`, unix(expiredBefore))
	if err != nil {
		return a, err
	}
	defer rows.Close()
	for rows.Next() {
		b, err := scanBuild(rows)
		if err != nil {
			return a, err
		}
		a.Failures = append(a.Failures, b)
	}
	return a, rows.Err()
}

func (s *Store) MarkReviewAlert(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE releases SET review_alert_at=? WHERE id=? AND state='held'`, unix(at), id)
	return err
}

func (s *Store) MarkApprovalAlert(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE releases SET approval_alert_pending=0 WHERE id=? AND state='published'`, id)
	return err
}

func (s *Store) MarkReviewReminder(ctx context.Context, at time.Time) error {
	// A single reminder covers all announced releases still awaiting review.
	_, err := s.db.ExecContext(ctx, `UPDATE releases SET review_alert_at=? WHERE state='held' AND review_alert_at>0`, unix(at))
	return err
}

func (s *Store) MarkBuildAlert(ctx context.Context, b catalog.Build, at time.Time) error {
	// An administrator can retry a tag while the webhook request is in flight.
	_, err := s.db.ExecContext(ctx, `UPDATE builds SET failure_alert_at=? WHERE id=? AND created_at=? AND state=?`, unix(at), b.ID, unix(b.CreatedAt), string(b.State))
	return err
}
