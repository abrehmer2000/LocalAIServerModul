package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A grant survives a restart of the central, can fail, and dropping it makes its join token unusable.
func TestSlotGrantSurvivesReopenAndDropRevokesToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	g := SlotGrant{NodeID: "m-m2-x", Parent: "m", Slot: 2, Model: "gemma", Token: "jt_a", TokenHash: "h1", State: SlotPending,
		Issued: now, Expires: now.Add(time.Hour)}
	if _, err = s.db.Exec(`INSERT INTO join_grants(hash,descriptor,expires) VALUES('h1','{}',?)`, g.Expires.Unix()); err != nil {
		t.Fatal(err)
	}
	if err = s.PutSlotGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.SlotGrants(ctx)
	if err != nil || len(got) != 1 || got[0].Token != "jt_a" || got[0].State != SlotPending || got[0].Slot != 2 {
		t.Fatalf("after reopen: %+v %v", got, err)
	}
	if err = s.FailSlotGrant(ctx, g.NodeID, "join_failed"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.SlotGrants(ctx); got[0].State != SlotFailed || got[0].Error != "join_failed" {
		t.Fatalf("not failed: %+v", got)
	}
	if !s.JoinGrantValid(ctx, "h1") {
		t.Fatal("token should be valid before the drop")
	}
	if err = s.DropSlotGrant(ctx, g.NodeID); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.SlotGrants(ctx); len(got) != 0 || s.JoinGrantValid(ctx, "h1") {
		t.Fatalf("grant or token left: %+v", got)
	}
}
