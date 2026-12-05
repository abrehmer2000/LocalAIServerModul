package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"localaiserver/internal/apikey"
)

// ErrKeyNotFound is returned when revoking an unknown or already revoked key.
var ErrKeyNotFound = errors.New("api key not found or already revoked")

// CreateKey stores k (hash only) and its audit event in one transaction.
func (s *Store) CreateKey(ctx context.Context, k apikey.Record, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = insertKey(ctx, tx, k); err != nil {
		return err
	}
	if err = appendTx(ctx, tx, Event{Type: "admin.key_created", KeyID: k.ID, Actor: actor}); err != nil {
		return err
	}
	return tx.Commit()
}

// ImportKeys stores keys with an audit event each, but only while the key table is empty.
// It reports whether the import happened.
func (s *Store) ImportKeys(ctx context.Context, keys []apikey.Record, actor string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM api_keys`).Scan(&n); err != nil || n != 0 || len(keys) == 0 {
		return false, err
	}
	for _, k := range keys {
		if err = insertKey(ctx, tx, k); err != nil {
			return false, err
		}
		if err = appendTx(ctx, tx, Event{Type: "admin.key_imported", KeyID: k.ID, Actor: actor}); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

func insertKey(ctx context.Context, tx *sql.Tx, k apikey.Record) error {
	created := k.Created
	if created == 0 {
		created = time.Now().Unix()
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO api_keys(id,sha256,owner,admin,created) VALUES(?,?,?,?,?)`,
		k.ID, k.SHA256, k.Owner, k.Admin, created)
	return err
}

// RevokeKey marks the key revoked and appends its audit event atomically.
func (s *Store) RevokeKey(ctx context.Context, id, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE api_keys SET revoked=1 WHERE id=? AND revoked=0`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrKeyNotFound
	}
	if err = appendTx(ctx, tx, Event{Type: "admin.key_revoked", KeyID: id, Actor: actor}); err != nil {
		return err
	}
	return tx.Commit()
}

// Keys returns every stored key, revoked ones included, oldest first.
func (s *Store) Keys(ctx context.Context) ([]apikey.Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,sha256,owner,admin,created,revoked FROM api_keys ORDER BY created, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []apikey.Record
	for rows.Next() {
		k := apikey.Record{Source: apikey.SourceDB}
		if err = rows.Scan(&k.ID, &k.SHA256, &k.Owner, &k.Admin, &k.Created, &k.Revoked); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
