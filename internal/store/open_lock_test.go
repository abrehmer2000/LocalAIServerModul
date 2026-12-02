package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// A restarting Zentrale may open the database while its predecessor still holds the
// write lock for a moment; Open must wait instead of failing with SQLITE_BUSY.
func TestOpenWaitsForABriefLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	holder, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	holder.SetMaxOpenConns(1)
	if _, err = holder.Exec(`BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(300 * time.Millisecond) // simulates the predecessor finishing its last write
		_, _ = holder.Exec(`COMMIT`)
		close(released)
	}()
	s, err = Open(path)
	<-released
	if err != nil {
		t.Fatalf("Open failed while a lock was held briefly: %v", err)
	}
	s.Close()
}

// SQLite does not run the busy handler in every contended case, and a restart can meet a
// predecessor's lock for longer than one busy_timeout; Open must retry the whole sequence.
func TestOpenRetriesWhenTheLockOutlastsTheBusyTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	holder, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	holder.SetMaxOpenConns(1)
	if _, err = holder.Exec(`BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	if _, err = openWithin(path, 50*time.Millisecond, 0); err == nil || !isBusy(err) {
		t.Fatalf("expected SQLITE_BUSY without retries, got %v", err)
	}
	go func() {
		time.Sleep(700 * time.Millisecond)
		_, _ = holder.Exec(`COMMIT`)
	}()
	if s, err = openWithin(path, 50*time.Millisecond, 10*time.Second); err != nil {
		t.Fatalf("Open did not retry past the busy timeout: %v", err)
	}
	s.Close()
}
