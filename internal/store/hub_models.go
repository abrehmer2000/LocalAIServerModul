package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"localaiserver/internal/management"
)

// ErrHubAliasTaken means the alias already names another artifact in the pins or the library.
var ErrHubAliasTaken = errors.New("hub_alias_taken")

// AddHubModel saves an approved open-library entry (profile is its catalog JSON) and pins its artifact in one step,
// so an entry never exists without its pin. Saving the identical entry again is a no-op; an alias that already holds
// another pin or entry is refused with ErrHubAliasTaken (a stale pin must never carry the new name).
func (s *Store) AddHubModel(ctx context.Context, m management.Model, profile string) error {
	data, _ := json.Marshal(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old string
	switch err = tx.QueryRowContext(ctx, "SELECT descriptor FROM model_pins WHERE id=?", m.ID).Scan(&old); {
	case err == nil:
		var pinned management.Model
		if json.Unmarshal([]byte(old), &pinned) != nil || pinned != m {
			return ErrHubAliasTaken
		}
	case errors.Is(err, sql.ErrNoRows):
		if _, err = tx.ExecContext(ctx, "INSERT INTO model_pins(id,descriptor) VALUES(?,?)", m.ID, string(data)); err != nil {
			return err
		}
	default:
		return err
	}
	switch err = tx.QueryRowContext(ctx, "SELECT profile FROM hub_models WHERE alias=?", m.ID).Scan(&old); {
	case err == nil:
		if old != profile {
			return ErrHubAliasTaken
		}
	case errors.Is(err, sql.ErrNoRows):
		if _, err = tx.ExecContext(ctx, "INSERT INTO hub_models(alias,profile) VALUES(?,?)", m.ID, profile); err != nil {
			return err
		}
	default:
		return err
	}
	return tx.Commit()
}

// RemoveHubModel deletes the open-library entry and its pin; it reports whether the entry existed.
func (s *Store) RemoveHubModel(ctx context.Context, alias string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "DELETE FROM hub_models WHERE alias=?", alias)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM model_pins WHERE id=?", alias); err != nil {
		return false, err
	}
	return true, tx.Commit()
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
