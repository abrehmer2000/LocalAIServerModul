package store

import (
	"context"
	"errors"
	"fmt"
	"localaiserver/internal/management"
	"path/filepath"
	"testing"
	"time"
)

func leaseStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

// An expired lease stays until it is released, also across a restart of the central.
func TestImportLeaseOutlivesExpiryAndRestart(t *testing.T) {
	s, path := leaseStore(t)
	ctx := context.Background()
	if err := s.CreateImportLease(ctx, "import-1", "app", time.Second, Event{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE import_leases SET expires=1`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.ImportLeases(ctx)
	if err != nil || len(got) != 1 || got[0].ID != "import-1" || got[0].KeyID != "app" {
		t.Fatalf("leases %+v %v", got, err)
	}
	if err = s.RenewImportLease(ctx, "import-1", "app", time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.ImportLeases(ctx); !got[0].Expires.After(time.Now()) {
		t.Fatalf("not renewed: %+v", got)
	}
	if ok, err := s.ReleaseImportLease(ctx, "import-1", "app", Event{KeyID: "app"}); err != nil || !ok {
		t.Fatalf("release %v %v", ok, err)
	}
	if ok, err := s.ReleaseImportLease(ctx, "import-1", "app", Event{KeyID: "app"}); err != nil || ok {
		t.Fatalf("second release %v %v", ok, err)
	}
}

func TestImportLeaseBelongsToItsKey(t *testing.T) {
	s, _ := leaseStore(t)
	ctx := context.Background()
	if err := s.CreateImportLease(ctx, "import-1", "app", time.Minute, Event{}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewImportLease(ctx, "import-1", "other", time.Minute); !errors.Is(err, management.ErrLeaseUnknown) {
		t.Fatalf("foreign renewal: %v", err)
	}
	if ok, err := s.ReleaseImportLease(ctx, "import-1", "other", Event{KeyID: "other"}); err != nil || ok {
		t.Fatalf("foreign release: %v %v", ok, err)
	}
	if ok, err := s.ReleaseImportLease(ctx, "import-1", "", Event{Actor: "admin:x"}); err != nil || !ok {
		t.Fatalf("operator release: %v %v", ok, err)
	}
	if err := s.RenewImportLease(ctx, "import-1", "app", time.Minute); !errors.Is(err, management.ErrLeaseUnknown) {
		t.Fatalf("a released lease came back: %v", err)
	}
}

func TestImportLeaseBounds(t *testing.T) {
	s, _ := leaseStore(t)
	ctx := context.Background()
	for _, ttl := range []time.Duration{0, management.MinImportLease - 1, management.MaxImportLease + 1} {
		if s.CreateImportLease(ctx, "x", "app", ttl, Event{}) == nil {
			t.Errorf("ttl %s accepted", ttl)
		}
	}
	for i := range management.MaxImportLeasesPerKey {
		if err := s.CreateImportLease(ctx, fmt.Sprint("l", i), "app", time.Minute, Event{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateImportLease(ctx, "more", "app", time.Minute, Event{}); !errors.Is(err, management.ErrLeaseLimit) {
		t.Fatalf("limit: %v", err)
	}
	if err := s.CreateImportLease(ctx, "other", "other", time.Minute, Event{}); err != nil {
		t.Fatalf("the limit of one key hit another: %v", err)
	}
}

// Creation and release are audited, renewals are not (one every 30 seconds would flood the chain).
func TestImportLeaseAudit(t *testing.T) {
	s, _ := leaseStore(t)
	ctx := context.Background()
	if err := s.CreateImportLease(ctx, "import-1", "app", time.Minute, Event{}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewImportLease(ctx, "import-1", "app", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReleaseImportLease(ctx, "import-1", "app", Event{KeyID: "app"}); err != nil {
		t.Fatal(err)
	}
	var types []string
	if _, err := s.Verify(ctx, func(r Record) error { types = append(types, r.Event.Type); return nil }); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(types) != "[import.lease_created import.lease_released]" {
		t.Fatalf("audit %v", types)
	}
}
