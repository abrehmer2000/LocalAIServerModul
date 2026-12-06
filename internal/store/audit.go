package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"localaiserver/internal/event"
	"time"
)

// Event is the audit event payload stored in the hash chain.
type Event = event.Event

// Record is one audit chain entry as stored and exported.
type Record struct {
	Sequence int64  `json:"sequence"`
	Time     string `json:"time"`
	Previous string `json:"previous_hash"`
	Event    Event  `json:"event"`
	Hash     string `json:"hash"`
}

func digest(payload []byte) string { v := sha256.Sum256(payload); return hex.EncodeToString(v[:]) }

// Append adds e to the hash chain in its own transaction.
// A wait for the store lock that outlasts ctx, or for a lock held by another process, fails with an
// error matching event.ErrTransient: nothing was written and the store itself is fine.
func (s *Store) Append(ctx context.Context, e Event) error {
	if err := s.mu.LockCtx(ctx); err != nil {
		return fmt.Errorf("%w: %w", event.ErrTransient, err)
	}
	defer s.mu.Unlock()
	err := s.appendLocked(ctx, e)
	if err != nil && isBusy(err) {
		err = fmt.Errorf("%w: %w", event.ErrTransient, err)
	}
	return err
}

func (s *Store) appendLocked(ctx context.Context, e Event) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = appendTx(ctx, tx, e); err != nil {
		return err
	}
	return tx.Commit()
}

func appendTx(ctx context.Context, tx *sql.Tx, e Event) error {
	var seq int64
	var prev string
	err := tx.QueryRowContext(ctx, `SELECT sequence,hash FROM audit ORDER BY sequence DESC LIMIT 1`).Scan(&seq, &prev)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	r := Record{Sequence: seq + 1, Time: time.Now().UTC().Format(time.RFC3339Nano), Previous: prev, Event: e}
	payload, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit(sequence,payload,hash) VALUES(?,?,?)`, r.Sequence, string(payload), digest(payload))
	if err != nil {
		return err
	}
	return nil
}

// Verify walks the whole chain and returns its head, calling yield for each record when non-nil.
// Suffix truncation is only detectable against a separately stored head.
func (s *Store) Verify(ctx context.Context, yield func(Record) error) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT sequence,payload,hash FROM audit ORDER BY sequence`)
	if err != nil {
		return Record{}, err
	}
	defer rows.Close()
	var head Record
	for rows.Next() {
		var seq int64
		var payload, h string
		if err = rows.Scan(&seq, &payload, &h); err != nil {
			return head, err
		}
		var r Record
		if err = json.Unmarshal([]byte(payload), &r); err != nil {
			return head, err
		}
		if seq != head.Sequence+1 || r.Sequence != seq || r.Previous != head.Hash || digest([]byte(payload)) != h {
			return head, fmt.Errorf("audit integrity violation at sequence %d", seq)
		}
		r.Hash = h
		head = r
		if yield != nil {
			if err = yield(r); err != nil {
				return head, err
			}
		}
	}
	return head, rows.Err()
}

// Recent returns the newest limit audit records, newest first.
func (s *Store) Recent(ctx context.Context, limit int) ([]Record, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("invalid limit")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT payload,hash FROM audit ORDER BY sequence DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Record, 0)
	for rows.Next() {
		var data, h string
		if err = rows.Scan(&data, &h); err != nil {
			return nil, err
		}
		var r Record
		if err = json.Unmarshal([]byte(data), &r); err != nil {
			return nil, err
		}
		r.Hash = h
		out = append(out, r)
	}
	return out, rows.Err()
}
