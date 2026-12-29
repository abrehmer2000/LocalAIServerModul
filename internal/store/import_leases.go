package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"localaiserver/internal/management"
	"time"
)

func checkLeaseTTL(ttl time.Duration) error {
	if ttl < management.MinImportLease || ttl > management.MaxImportLease {
		return fmt.Errorf("import lease of %s: outside %s to %s", ttl, management.MinImportLease, management.MaxImportLease)
	}
	return nil
}

// CreateImportLease stores a new lease and audits it with e; the outcome of the event is the lease ID.
func (s *Store) CreateImportLease(ctx context.Context, id, keyID string, ttl time.Duration, e Event) error {
	if err := checkLeaseTTL(ttl); err != nil {
		return err
	}
	return s.leaseTx(ctx, func(tx *sql.Tx) error {
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM import_leases WHERE key_id=?`, keyID).Scan(&held); err != nil {
			return err
		}
		if held >= management.MaxImportLeasesPerKey {
			return management.ErrLeaseLimit
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO import_leases(id,key_id,expires) VALUES(?,?,?)`,
			id, keyID, time.Now().Add(ttl).Unix()); err != nil {
			return err
		}
		e.Type, e.KeyID, e.Outcome = "import.lease_created", keyID, id
		return appendTx(ctx, tx, e)
	})
}

// RenewImportLease extends a lease of keyID. Renewals are frequent and carry no news, so they are not audited.
func (s *Store) RenewImportLease(ctx context.Context, id, keyID string, ttl time.Duration) error {
	if err := checkLeaseTTL(ttl); err != nil {
		return err
	}
	return s.leaseTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE import_leases SET expires=? WHERE id=? AND key_id=?`, time.Now().Add(ttl).Unix(), id, keyID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(management.ErrLeaseUnknown, err)
		}
		return nil
	})
}

// ReleaseImportLease removes a lease and reports whether there was one. An empty keyID removes the lease of any key
// (the operator); a missing lease is not an error, so a repeated release is harmless.
func (s *Store) ReleaseImportLease(ctx context.Context, id, keyID string, e Event) (released bool, err error) {
	err = s.leaseTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM import_leases WHERE id=? AND (key_id=? OR ?='')`, id, keyID, keyID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		released = true
		e.Type, e.Outcome = "import.lease_released", id
		return appendTx(ctx, tx, e)
	})
	return released && err == nil, err
}

// ImportLeases returns every lease that was not released, the oldest expiry first.
func (s *Store) ImportLeases(ctx context.Context) ([]management.ImportLease, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,key_id,expires FROM import_leases ORDER BY expires,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []management.ImportLease{}
	for rows.Next() {
		var l management.ImportLease
		var expires int64
		if err = rows.Scan(&l.ID, &l.KeyID, &expires); err != nil {
			return nil, err
		}
		l.Expires = time.Unix(expires, 0).UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}

// leaseTx runs do in one transaction under the store lock; the lock wait ends with ctx.
func (s *Store) leaseTx(ctx context.Context, do func(*sql.Tx) error) error {
	if err := s.mu.LockCtx(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = do(tx); err != nil {
		return err
	}
	return tx.Commit()
}
