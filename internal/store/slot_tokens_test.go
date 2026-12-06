package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestSlotGrantTokensExpireAndStayOutOfSnapshots(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	for id, expires := range map[string]time.Time{"old": now.Add(-time.Minute), "live": now.Add(time.Hour)} {
		g := SlotGrant{NodeID: id, Parent: "m", Slot: 2, Model: "gemma", Token: "jt_" + id, TokenHash: "h" + id, State: SlotPending,
			Issued: now, Expires: expires}
		if err = s.PutSlotGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.ExpireSlotGrants(ctx); err != nil {
		t.Fatal(err)
	}
	byID := func(s *Store) map[string]SlotGrant {
		got, err := s.SlotGrants(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]SlotGrant{}
		for _, g := range got {
			m[g.NodeID] = g
		}
		return m
	}
	if g := byID(s); g["old"].State != SlotFailed || g["old"].Error != SlotErrorExpired || g["old"].Token != "" || g["live"].Token == "" {
		t.Fatalf("expiry: %+v", g)
	}
	path := filepath.Join(t.TempDir(), "snapshot.db")
	if err = s.Snapshot(ctx, path); err != nil {
		t.Fatal(err)
	}
	snap, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if g := byID(snap); g["live"].Token != "" || g["live"].State != SlotFailed || g["live"].Error != SlotErrorExpired {
		t.Fatalf("restored snapshot keeps a live token or a pending grant: %+v", g)
	}
	if byID(s)["live"].Token == "" {
		t.Fatal("snapshot must not touch the live database")
	}
}
