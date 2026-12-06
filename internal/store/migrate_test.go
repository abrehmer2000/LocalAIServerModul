package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func schemaVersion(t *testing.T, s *Store) int {
	t.Helper()
	var v int
	if err := s.db.QueryRow(`SELECT version FROM schema_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func tableExists(t *testing.T, s *Store, name string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// seedLegacy builds a database at an older schema version with a short audit chain.
func seedLegacy(t *testing.T, path string, version int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE schema_version(version INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations() {
		if m.version > version {
			break
		}
		if _, err = db.Exec(m.sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(`INSERT INTO schema_version VALUES(?)`, version); err != nil {
		t.Fatal(err)
	}
	legacy := &Store{db: db}
	for i := 0; i < 3; i++ {
		if err = legacy.Append(context.Background(), Event{Type: "gateway.started"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFreshDatabaseReachesLatestVersion(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := schemaVersion(t, s); v != 7 {
		t.Fatalf("version = %d, want 7", v)
	}
	for _, table := range []string{"api_keys", "settings", "audit", "devices"} {
		if !tableExists(t, s, table) {
			t.Errorf("table %s missing", table)
		}
	}
}

func TestMigrationFromV3KeepsChainAndWritesBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	seedLegacy(t, path, 3)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := schemaVersion(t, s); v != 7 || !tableExists(t, s, "api_keys") || !tableExists(t, s, "settings") {
		t.Fatalf("not migrated: version %d", v)
	}
	if head, err := s.Verify(context.Background(), nil); err != nil || head.Sequence != 3 {
		t.Fatalf("chain head = %d, err = %v", head.Sequence, err)
	}
	if _, err = os.Stat(path + ".pre-v7.bak"); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
}

func TestFutureSchemaIsRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	seedLegacy(t, path, 3)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE schema_version SET version=8`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err = Open(path); err == nil || !strings.Contains(err.Error(), "unsupported audit schema") {
		t.Fatalf("err = %v", err)
	}
}

func TestMigrationFromV5AddsNodeDemandAndKeepsGrants(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	seedLegacy(t, path, 5)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO slot_grants(node_id,parent,slot,model,token,token_hash,issued,expires)
 VALUES('n','p',2,'m','t','h',1,2)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := schemaVersion(t, s); v != 7 || !tableExists(t, s, "node_demand") {
		t.Fatalf("not migrated: version %d", v)
	}
	if g, err := s.SlotGrants(context.Background()); err != nil || len(g) != 1 || g[0].NodeID != "n" {
		t.Fatalf("grants %v, err %v", g, err)
	}
	ctx := context.Background()
	if err = s.PutNodeDemand(ctx, "n", NodeDemand{OnDemand: true, IdleSeconds: 300}); err != nil {
		t.Fatal(err)
	}
	if err = s.PutNodeDemand(ctx, "n", NodeDemand{OnDemand: false, IdleSeconds: 60}); err != nil {
		t.Fatal(err)
	}
	if d, err := s.NodeDemands(ctx); err != nil || d["n"] != (NodeDemand{false, 60}) || len(d) != 1 {
		t.Fatalf("%v %v", d, err)
	}
	if err = s.DropNodeDemand(ctx, "n"); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.NodeDemands(ctx); len(d) != 0 {
		t.Fatalf("not dropped: %v", d)
	}
}
