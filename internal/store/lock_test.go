package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"localaiserver/internal/event"
)

func TestAppendLockWaitHonoursContextAndIsTransient(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.mu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = s.Append(ctx, Event{Type: "x"})
	s.mu.Unlock()
	if !errors.Is(err, event.ErrTransient) || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
	if err = s.Append(context.Background(), Event{Type: "x"}); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotDoesNotTakeWriterLock(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.mu.Lock() // an Append in flight
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = s.Snapshot(ctx, filepath.Join(t.TempDir(), "snap.db")); err != nil {
		t.Fatalf("snapshot waited for the writer lock: %v", err)
	}
}
