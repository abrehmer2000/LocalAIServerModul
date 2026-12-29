package store

import (
	"context"
	"errors"
	"fmt"
	"os"
)

type migration struct {
	version int
	sql     string
}

// migrations are applied in order; existing entries must never change, only append.
func migrations() []migration {
	return []migration{
		{version: 1, sql: `
 CREATE TABLE IF NOT EXISTS audit(sequence INTEGER PRIMARY KEY, payload TEXT NOT NULL, hash TEXT NOT NULL);
 CREATE TRIGGER IF NOT EXISTS audit_no_update BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT,'append-only'); END;
 CREATE TRIGGER IF NOT EXISTS audit_no_delete BEFORE DELETE ON audit BEGIN SELECT RAISE(ABORT,'append-only'); END;`},
		{version: 2, sql: `
 CREATE TABLE IF NOT EXISTS join_grants(hash TEXT PRIMARY KEY, descriptor TEXT NOT NULL,
   expires INTEGER NOT NULL, consumed INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS devices(id TEXT PRIMARY KEY, descriptor TEXT NOT NULL, fingerprint TEXT NOT NULL,
   previous_fingerprint TEXT NOT NULL DEFAULT '', previous_until INTEGER NOT NULL DEFAULT 0, revoked INTEGER NOT NULL DEFAULT 0);`},
		{version: 3, sql: `
 CREATE TABLE IF NOT EXISTS management(node_id TEXT PRIMARY KEY, plan TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS model_pins(id TEXT PRIMARY KEY, descriptor TEXT NOT NULL);`},
		{version: 4, sql: `
 CREATE TABLE IF NOT EXISTS api_keys(id TEXT PRIMARY KEY, sha256 TEXT NOT NULL UNIQUE, owner TEXT NOT NULL,
   admin INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT NOT NULL, updated INTEGER NOT NULL);`},
		{version: 5, sql: `
 CREATE TABLE IF NOT EXISTS slot_grants(node_id TEXT PRIMARY KEY, parent TEXT NOT NULL, slot INTEGER NOT NULL,
   model TEXT NOT NULL, existing_model TEXT NOT NULL DEFAULT '', token TEXT NOT NULL, token_hash TEXT NOT NULL,
   state TEXT NOT NULL DEFAULT 'pending', error TEXT NOT NULL DEFAULT '', issued INTEGER NOT NULL, expires INTEGER NOT NULL);`},
		// The on-demand choice made when a further model was added; it outlives the grant, which ends with the agent's
		// acknowledgement, and is used until the slot device has a plan of its own.
		{version: 6, sql: `
 CREATE TABLE IF NOT EXISTS node_demand(node_id TEXT PRIMARY KEY, on_demand INTEGER NOT NULL, idle_seconds INTEGER NOT NULL);`},
		// Library models (any Hugging Face GGUF an operator approved by hash): catalog profile as JSON.
		{version: 7, sql: `
 CREATE TABLE IF NOT EXISTS hub_models(alias TEXT PRIMARY KEY, profile TEXT NOT NULL);`},
		// A slot that deploy added starts by itself once its device has joined; approve is the operator's file hash.
		{version: 8, sql: `
 CREATE TABLE IF NOT EXISTS slot_starts(node_id TEXT PRIMARY KEY, approve TEXT NOT NULL DEFAULT '');`},
		// The error code of an automatic start that was refused; the entry stays so the dashboard can show it.
		{version: 9, sql: `
 ALTER TABLE slot_starts ADD COLUMN error TEXT NOT NULL DEFAULT '';`},
		// Running imports of clients; a row blocks stopping or restarting a model until it is released.
		{version: 10, sql: `
 CREATE TABLE IF NOT EXISTS import_leases(id TEXT PRIMARY KEY, key_id TEXT NOT NULL, expires INTEGER NOT NULL);`},
	}
}

func targetVersion() int { return migrations()[len(migrations())-1].version }

// migrate brings the schema to the newest version. Version 0 marks a database without history.
func (s *Store) migrate(ctx context.Context, path string) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version(version INTEGER NOT NULL);
 INSERT INTO schema_version SELECT 0 WHERE NOT EXISTS(SELECT 1 FROM schema_version);`); err != nil {
		return err
	}
	var version int
	if err := s.db.QueryRowContext(ctx, `SELECT version FROM schema_version`).Scan(&version); err != nil ||
		version < 0 || version > targetVersion() {
		return errors.New("unsupported audit schema")
	}
	if version >= 1 && version < targetVersion() {
		if err := s.backupBeforeMigrate(ctx, path); err != nil {
			return fmt.Errorf("pre-migration snapshot: %w", err)
		}
	}
	for _, m := range migrations() {
		if m.version <= version {
			continue
		}
		if err := s.apply(ctx, m); err != nil {
			return fmt.Errorf("migrate to v%d: %w", m.version, err)
		}
	}
	return nil
}

// backupBeforeMigrate is the rollback path: downgrading after v4 is not supported.
func (s *Store) backupBeforeMigrate(ctx context.Context, path string) error {
	err := s.Snapshot(ctx, fmt.Sprintf("%s.pre-v%d.bak", path, targetVersion()))
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

func (s *Store) apply(ctx context.Context, m migration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, m.sql); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE schema_version SET version=?`, m.version); err != nil {
		return err
	}
	return tx.Commit()
}
