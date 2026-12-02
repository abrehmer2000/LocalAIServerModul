package store

import (
	"context"
	"database/sql"
	"net/url"
	"time"
)

// SetSetting stores value under key in the settings table.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO settings(key,value,updated) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated=excluded.updated`,
		key,
		value,
		time.Now().Unix(),
	)
	return err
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
