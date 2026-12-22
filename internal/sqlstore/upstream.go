package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"dred/internal/catalog"
)

func (s *Store) LinkedProjects(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM projects WHERE state = 'listed' AND repo <> '' AND kind IN ('addon','native') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) Upstream(ctx context.Context, p catalog.Project) (catalog.UpstreamCheck, error) {
	var c catalog.UpstreamCheck
	var at int64
	var files string
	err := s.db.QueryRowContext(ctx, `SELECT checked_at,tag,problem,fingerprints FROM upstream_checks WHERE project_id=? AND repo=?`, p.ID, p.Repo).Scan(&at, &c.Tag, &c.Problem, &files)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	c.CheckedAt = fromUnix(at)
	err = json.Unmarshal([]byte(files), &c.Fingerprints)
	return c, err
}

func (s *Store) SaveUpstream(ctx context.Context, p catalog.Project, c catalog.UpstreamCheck) error {
	files, err := json.Marshal(c.Fingerprints)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO upstream_checks(project_id,repo,checked_at,tag,problem,fingerprints) VALUES(?,?,?,?,?,?)
 ON CONFLICT(project_id) DO UPDATE SET repo=excluded.repo,checked_at=excluded.checked_at,tag=excluded.tag,problem=excluded.problem,fingerprints=excluded.fingerprints`, p.ID, p.Repo, unix(c.CheckedAt), c.Tag, c.Problem, string(files))
	return err
}
