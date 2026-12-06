package store

import (
	"context"
	"encoding/json"

	"localaiserver/internal/management"
)

// AddHubModel saves an approved open-library entry (profile is its catalog JSON) and pins its artifact in one step,
// so an entry never exists without its pin. Saving the same alias again keeps the first entry and pin.
func (s *Store) AddHubModel(ctx context.Context, m management.Model, profile string) error {
	data, _ := json.Marshal(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_models(alias,profile) VALUES(?,?)", m.ID, profile); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO model_pins(id,descriptor) VALUES(?,?)", m.ID, string(data)); err != nil {
		return err
	}
	return tx.Commit()
}

// HubModels returns the catalog JSON of every approved open-library entry.
func (s *Store) HubModels(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT profile FROM hub_models ORDER BY alias")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err = rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
