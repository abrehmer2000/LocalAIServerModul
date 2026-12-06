package store

import (
	"context"
	"database/sql"
	"os"
)

// Snapshot writes a consistent SQLite image including WAL contents. The caller
// supplies a nonexistent path inside a private directory; never copy a live DB.
func (s *Store) Snapshot(ctx context.Context, path string) error {
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		return os.ErrExist
	}
	e := s.vacuumInto(ctx, path)
	if e == nil {
		e = os.Chmod(path, 0600)
	}
	if e == nil {
		e = clearSnapshotTokens(ctx, path)
	}
	return e
}

// vacuumInto copies the database over a separate read-only connection, not under s.mu: in WAL mode VACUUM INTO
// reads one consistent snapshot (WAL included) and does not block the writer, so a long backup cannot stall
// Append and with it every request. Only the pre-migration backup runs before that connection is known; nothing
// else uses the store then, so it takes the writer.
func (s *Store) vacuumInto(ctx context.Context, path string) error {
	if s.snapDSN == "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path)
		return err
	}
	db, err := sql.Open("sqlite", s.snapDSN)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// clearSnapshotTokens removes the live slot join tokens from the copy: a backup must not be able to enroll a device.
// Pending grants become failed ("expired") so an administrator can retry them after a restore.
func clearSnapshotTokens(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	var tables int // databases from before schema version 5 have no grants (pre-migration snapshots)
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='slot_grants'`).Scan(&tables); err != nil || tables == 0 {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE slot_grants SET token='', state=CASE WHEN state=? THEN ? ELSE state END,
 error=CASE WHEN state=? THEN ? ELSE error END`, SlotPending, SlotFailed, SlotPending, SlotErrorExpired)
	return err
}
