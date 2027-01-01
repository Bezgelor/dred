package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"dred/internal/catalog"
)

func (s *Store) Component(ctx context.Context, id string) (*catalog.ComponentRules, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT rules FROM native_components WHERE project_id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rules catalog.ComponentRules
	if err = json.Unmarshal([]byte(raw), &rules); err != nil {
		return nil, err
	}
	return &rules, nil
}

func (s *Store) SetComponent(ctx context.Context, id string, rules *catalog.ComponentRules) error {
	if rules == nil {
		result, err := s.db.ExecContext(ctx, `DELETE FROM native_components WHERE project_id=? AND NOT EXISTS (SELECT 1 FROM releases WHERE upstream_component=?)`, id, id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			if existing, err := s.Component(ctx, id); err != nil {
				return err
			} else if existing != nil {
				return catalog.ErrConflict
			}
		}
		return nil
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO native_components(project_id,rules) VALUES(?,?) ON CONFLICT(project_id) DO UPDATE SET rules=excluded.rules`, id, string(raw))
	return err
}

// Only a listed component with a published stable build is offered to players.
// Owners can configure it ahead of its first release.
func (s *Store) ComponentOffers(ctx context.Context, parent string, editing bool) ([]catalog.ComponentOffer, error) {
	q := `SELECT p.id,p.name,c.rules,COALESCE(o.parent_id,''),COALESCE(o.preselected,0),COALESCE(o.description,''),COALESCE(o.windows,1),COALESCE(o.linux,1)
 FROM native_components c JOIN projects p ON p.id=c.project_id
 LEFT JOIN component_offers o ON o.component_id=c.project_id AND o.parent_id=?
 WHERE p.kind='native' AND p.id<>? AND p.state='listed' AND p.discovery=0`
	if !editing {
		q += ` AND o.parent_id IS NOT NULL AND EXISTS (SELECT 1 FROM releases r WHERE r.project_id=p.id AND r.channel='release' AND r.state='published' AND r.signature<>'' AND r.key_id<>'')`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY p.name`, parent, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []catalog.ComponentOffer
	for rows.Next() {
		var item catalog.ComponentOffer
		var raw, owner string
		var pre, windows, linux int
		if err = rows.Scan(&item.ID, &item.Name, &raw, &owner, &pre, &item.Description, &windows, &linux); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &item.Rules); err != nil {
			return nil, err
		}
		item.Enabled = owner != ""
		item.Windows = windows == 1 && item.Rules.Windows
		item.Linux = linux == 1 && item.Rules.Linux
		if !editing {
			if !item.Windows && !item.Linux {
				continue
			}
			item.Rules.Windows, item.Rules.Linux = item.Windows, item.Linux
		}
		item.Preselected = pre == 1
		all = append(all, item)
	}
	return all, rows.Err()
}

func (s *Store) SetComponentOffer(ctx context.Context, parent string, item catalog.ComponentOffer) error {
	if !item.Enabled {
		_, err := s.db.ExecContext(ctx, `DELETE FROM component_offers WHERE parent_id=? AND component_id=?`, parent, item.ID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO component_offers(parent_id,component_id,preselected,description,windows,linux) VALUES(?,?,?,?,?,?) ON CONFLICT(parent_id,component_id) DO UPDATE SET preselected=excluded.preselected,description=excluded.description,windows=excluded.windows,linux=excluded.linux`, parent, item.ID, b2i(item.Preselected), item.Description, b2i(item.Windows), b2i(item.Linux))
	return err
}
