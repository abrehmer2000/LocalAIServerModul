package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/internal/apikey"
)

func TestKeysImportOnceCreateRevokeAndAudit(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	seed := []apikey.Record{{ID: "local-preview", Owner: "local-preview", Admin: true, SHA256: strings.Repeat("a", 64)}}
	if ok, err := s.ImportKeys(ctx, seed, "system"); !ok || err != nil {
		t.Fatalf("first import: %v %v", ok, err)
	}
	if ok, _ := s.ImportKeys(ctx, seed, "system"); ok {
		t.Fatal("import repeated")
	}
	if err = s.CreateKey(ctx, apikey.Record{ID: "k2", Owner: "o", SHA256: strings.Repeat("b", 64)}, "admin:x"); err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeKey(ctx, "k2", "admin:x"); err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeKey(ctx, "k2", "admin:x"); err != ErrKeyNotFound {
		t.Fatalf("second revoke: %v", err)
	}
	keys, _ := s.Keys(ctx)
	// Same-second keys list in insertion order: the imported key first.
	if len(keys) != 2 || keys[0].ID != "local-preview" || keys[0].Revoked || !keys[1].Revoked {
		t.Fatalf("keys %+v", keys)
	}
	var types []string
	if _, err = s.Verify(ctx, func(r Record) error { types = append(types, r.Event.Type); return nil }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(types, ","); got != "admin.key_imported,admin.key_created,admin.key_revoked" {
		t.Fatalf("audit %s", got)
	}
}
