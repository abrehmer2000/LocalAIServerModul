package audit

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Active runs on the read-only pool, so a long write transaction on the single writer
// connection (an append, a backup) must not stall request routing.
func TestActiveIsNotBlockedByTheWriterConnection(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.db.Exec(`INSERT INTO devices(id, descriptor, fingerprint) VALUES('n', '{}', 'f')`); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(context.Background(), nil) // holds the only writer connection
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE devices SET descriptor='{"x":1}' WHERE id='n'`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	active, err := s.Active(ctx, "n")
	if err != nil || !active {
		t.Fatalf("Active blocked or wrong while writer busy: %v %v", active, err)
	}
	if active, err = s.Active(ctx, "missing"); err != nil || active {
		t.Fatalf("unknown device: %v %v", active, err)
	}
}
