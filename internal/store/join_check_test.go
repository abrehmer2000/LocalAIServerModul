package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"localaiserver/internal/config"
)

func TestJoinGrantValidDoesNotConsume(t *testing.T) {
	t.Parallel()
	s, err := Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() // Windows cannot remove TempDir while the DB handles are open
	ctx := context.Background()
	if s.JoinGrantValid(ctx, "grant") {
		t.Fatal("unknown grant reported valid")
	}
	if err = s.IssueJoin(ctx, "grant", config.Node{ID: "node", Model: "chat"}, time.Now().Add(time.Minute), "admin"); err != nil {
		t.Fatal(err)
	}
	first, second := s.JoinGrantValid(ctx, "grant"), s.JoinGrantValid(ctx, "grant")
	if !first || !second {
		t.Fatal("fresh grant must stay valid across checks")
	}
	if _, _, err = s.Join(ctx, "grant", func(config.Node) (string, string, error) { return "cert", "fp", nil }); err != nil {
		t.Fatal(err)
	}
	if s.JoinGrantValid(ctx, "grant") {
		t.Fatal("consumed grant reported valid")
	}
}
