// Package store persists all gateway state: the audit hash chain, devices, plans and settings.
package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
)

// Store is the single SQLite-backed persistence handle; methods are safe for concurrent use.
type Store struct {
	db *sql.DB
	// ro is a separate read-only connection pool for hot-path lookups (Active). In WAL
	// mode readers are not blocked by the writer connection, so a long backup or append
	// on db never stalls request routing.
	ro *sql.DB
	mu sync.Mutex
}

// Open opens (creating if needed) the database at path, migrates it and verifies the audit chain.
func Open(path string) (*Store, error) {
	uriPath, err := prepareFile(path)
	if err != nil {
		return nil, err
	}
	// busy_timeout must be part of the DSN: set via Exec it would only apply after the
	// journal_mode switch, which then fails at once while a restarting predecessor still
	// holds the lock.
	dsn := (&url.URL{Scheme: "file", Path: uriPath, RawQuery: "_txlock=immediate&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;`); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err = s.migrate(context.Background(), path); err != nil {
		db.Close()
		return nil, err
	}
	roDSN := (&url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro&_pragma=busy_timeout(400)&_pragma=query_only(1)"}).String()
	if s.ro, err = sql.Open("sqlite", roDSN); err != nil {
		db.Close()
		return nil, err
	}
	s.ro.SetMaxOpenConns(4)
	if _, err = s.Verify(context.Background(), nil); err != nil {
		s.ro.Close()
		db.Close()
		return nil, err
	}
	return s, nil
}

// prepareFile creates the private database file and returns its absolute URI path.
func prepareFile(path string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	f.Close()
	return absoluteURIPath(path)
}

// absoluteURIPath converts path to the slash-separated absolute form a file: URI needs.
func absoluteURIPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	uriPath := filepath.ToSlash(absolute)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	return uriPath, nil
}

// Close drains the single database connection before returning. A canceled SQL
// transaction may still be rolling back after its caller returned; sql.DB.Close
// alone does not wait for that borrowed connection to release its file handle.
// Callers must stop request/monitor goroutines before closing their store.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	roErr := s.ro.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return errors.Join(roErr, ctx.Err(), s.db.Close())
	}
	closeErr := s.db.Close()
	return errors.Join(roErr, closeErr, conn.Close())
}
