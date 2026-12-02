package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"localaiserver/internal/config"
	"strconv"
	"time"
)

// ErrCredential is returned for any unusable join token or device credential, without saying which.
var ErrCredential = errors.New("invalid, expired, consumed or revoked credential")

// Device is the operator-visible state of one enrolled node.
type Device struct {
	Node          config.Node
	Fingerprint   string
	Previous      string
	PreviousUntil int64
	Revoked       bool
}

// IssueJoin stores a single-use join grant for node n, keyed by the token hash.
func (s *Store) IssueJoin(ctx context.Context, hash string, n config.Node, expires time.Time, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM devices WHERE id=?`, n.ID).Scan(&exists)
	if err != nil {
		return err
	}
	if exists != 0 {
		return errors.New("device ID already exists; use a new ID")
	}
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO join_grants(hash,descriptor,expires) VALUES(?,?,?)`, hash, string(data), expires.Unix())
	if err != nil {
		return err
	}
	if err = appendTx(ctx, tx, Event{Type: "node.join_token_issued", NodeID: n.ID, Model: n.Model, Actor: actor}); err != nil {
		return err
	}
	return tx.Commit()
}

// Join consumes the grant and appends its audit event in the same transaction.
// Join consumes the grant for hash and enrolls the device returned by issue, atomically.
func (s *Store) Join(ctx context.Context, hash string, issue func(config.Node) (string, string, error)) (config.Node, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n config.Node
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return n, "", err
	}
	defer tx.Rollback()
	var data string
	err = tx.QueryRowContext(
		ctx,
		`SELECT descriptor FROM join_grants WHERE hash=? AND consumed=0 AND expires>?`,
		hash,
		time.Now().Unix(),
	).Scan(&data)
	if err != nil {
		return n, "", ErrCredential
	}
	if err = json.Unmarshal([]byte(data), &n); err != nil {
		return n, "", err
	}
	cert, fingerprint, err := issue(n)
	if err != nil {
		return n, "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO devices(id,descriptor,fingerprint) VALUES(?,?,?)`, n.ID, data, fingerprint)
	if err != nil {
		return n, "", err
	}
	_, err = tx.ExecContext(ctx, `UPDATE join_grants SET consumed=1 WHERE hash=?`, hash)
	if err != nil {
		return n, "", err
	}
	if err = appendTx(
		ctx,
		tx,
		Event{Type: "node.joined", NodeID: n.ID, Model: n.Model, Revision: n.Revision, Actor: "device:" + n.ID},
	); err != nil {
		return n, "", err
	}
	return n, cert, tx.Commit()
}

// Devices lists all enrolled devices.
func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT descriptor,fingerprint,previous_fingerprint,previous_until,revoked FROM devices ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		var data string
		if err = rows.Scan(&data, &d.Fingerprint, &d.Previous, &d.PreviousUntil, &d.Revoked); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &d.Node); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Active reports whether device id is enrolled and not revoked. It is an indexed point
// lookup, cheap enough to run on every node selection, so out-of-process revocations
// (for example by the CLI) take effect immediately.
func (s *Store) Active(ctx context.Context, id string) (bool, error) {
	var one int
	err := s.ro.QueryRowContext(ctx, `SELECT 1 FROM devices WHERE id=? AND revoked=0`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Device returns the node for id if fingerprint is current or inside its renewal grace window.
func (s *Store) Device(ctx context.Context, id, fingerprint string) (config.Node, error) {
	var n config.Node
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT descriptor FROM devices WHERE id=? AND revoked=0 `+
		`AND (fingerprint=? OR (previous_fingerprint=? AND previous_until>?))`, id, fingerprint, fingerprint, time.Now().Unix()).Scan(&data)
	if err != nil {
		return n, ErrCredential
	}
	err = json.Unmarshal([]byte(data), &n)
	return n, err
}

// Renew rotates the device fingerprint; the previous one stays valid for 10 minutes.
func (s *Store) Renew(ctx context.Context, id, authenticatedFingerprint, fingerprint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(
		ctx,
		`UPDATE devices SET previous_fingerprint=?,previous_until=?,fingerprint=? WHERE id=? AND revoked=0 AND (fingerprint=? OR `+
			`(previous_fingerprint=? AND previous_until>?))`,
		authenticatedFingerprint,
		time.Now().Add(10*time.Minute).Unix(),
		fingerprint,
		id,
		authenticatedFingerprint,
		authenticatedFingerprint,
		time.Now().Unix(),
	)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count != 1 {
		return ErrCredential
	}
	if err = appendTx(ctx, tx, Event{Type: "node.certificate_renewed", NodeID: id, Actor: "device:" + id}); err != nil {
		return err
	}
	return tx.Commit()
}

// SetGrant stores a new capacity grant for an active device and audits it in the same transaction.
// It returns sql.ErrNoRows for an unknown or revoked device.
func (s *Store) SetGrant(ctx context.Context, id string, capacity int, actor string) (config.Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n config.Node
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return n, err
	}
	defer tx.Rollback()
	var data string
	if err = tx.QueryRowContext(ctx, `SELECT descriptor FROM devices WHERE id=? AND revoked=0`, id).Scan(&data); err != nil {
		return n, err
	}
	if err = json.Unmarshal([]byte(data), &n); err != nil {
		return n, err
	}
	old := n.Capacity
	n.Capacity = capacity
	updated, err := json.Marshal(n)
	if err != nil {
		return n, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE devices SET descriptor=? WHERE id=?`, string(updated), id); err != nil {
		return n, err
	}
	outcome := "grant=" + strconv.Itoa(old) + "->" + strconv.Itoa(capacity)
	if err = appendTx(ctx, tx, Event{Type: "node.grant_changed", NodeID: id, Actor: actor, Outcome: outcome}); err != nil {
		return n, err
	}
	return n, tx.Commit()
}

// Revoke permanently disables device id and audits the actor.
func (s *Store) Revoke(ctx context.Context, id, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `UPDATE devices SET revoked=1 WHERE id=? AND revoked=0`, id)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		return sql.ErrNoRows
	}
	if err = appendTx(ctx, tx, Event{Type: "node.revoked", NodeID: id, Actor: actor}); err != nil {
		return err
	}
	return tx.Commit()
}
