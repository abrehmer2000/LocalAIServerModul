package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"time"
)

// Setting returns the value stored under key; ok is false when the key is not set.
func (s *Store) Setting(ctx context.Context, key string) (value string, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

// SetSetting stores value under key. A non-empty actor adds an admin.settings_changed audit
// event (the key only, never the value) in the same transaction; internal bookkeeping passes "".
func (s *Store) SetSetting(ctx context.Context, key, value, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO settings(key,value,updated) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated=excluded.updated`,
		key,
		value,
		time.Now().Unix(),
	)
	if err != nil {
		return err
	}
	if actor != "" {
		if err = appendTx(ctx, tx, Event{Type: "admin.settings_changed", Actor: actor, Outcome: key}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReadSetting reads one setting from the database file at path without migrating or locking
// it; ok is false when the file, table or key is missing or unreadable.
func ReadSetting(path, key string) (value string, ok bool) {
	uriPath, err := absoluteURIPath(path)
	if err != nil {
		return "", false
	}
	dsn := (&url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro&_pragma=busy_timeout(400)&_pragma=query_only(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "", false
	}
	defer db.Close()
	if db.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&value) != nil {
		return "", false
	}
	return value, true
}
