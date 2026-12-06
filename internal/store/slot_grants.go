package store

import (
	"context"
	"database/sql"
	"time"
)

// SlotGrant states. A grant leaves the table when the agent acknowledges success or an administrator discards it.
const (
	SlotPending = "pending"
	SlotFailed  = "failed"
)

// SlotErrorExpired is the error of a grant whose token ran out; it equals management.SlotErrorExpired.
const SlotErrorExpired = "expired"

// SlotGrant is an enrollment for a further model on an enrolled machine, kept until the agent has applied it.
// The token is stored as issued because the central repeats it with every heartbeat until it is acknowledged;
// it is cleared as soon as the grant ends and never reaches a snapshot.
type SlotGrant struct {
	NodeID, Parent, Model, ExistingModel string
	Token, TokenHash, State, Error       string
	Slot                                 int
	Issued, Expires                      time.Time
}

// PutSlotGrant stores a new pending grant.
func (s *Store) PutSlotGrant(ctx context.Context, g SlotGrant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO slot_grants(node_id,parent,slot,model,existing_model,token,token_hash,issued,expires)
 VALUES(?,?,?,?,?,?,?,?,?)`, g.NodeID, g.Parent, g.Slot, g.Model, g.ExistingModel, g.Token, g.TokenHash, g.Issued.Unix(), g.Expires.Unix())
	return err
}

// SlotGrants lists all grants, oldest first.
func (s *Store) SlotGrants(ctx context.Context) ([]SlotGrant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id,parent,slot,model,existing_model,token,token_hash,state,error,issued,expires
 FROM slot_grants ORDER BY issued, node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SlotGrant
	for rows.Next() {
		var g SlotGrant
		var issued, expires int64
		err = rows.Scan(&g.NodeID, &g.Parent, &g.Slot, &g.Model, &g.ExistingModel, &g.Token, &g.TokenHash, &g.State, &g.Error,
			&issued, &expires)
		if err != nil {
			return nil, err
		}
		g.Issued, g.Expires = time.Unix(issued, 0), time.Unix(expires, 0)
		out = append(out, g)
	}
	return out, rows.Err()
}

// FailSlotGrant marks a grant as failed with a fixed error code; it is not delivered again.
func (s *Store) FailSlotGrant(ctx context.Context, nodeID, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE slot_grants SET state=?, error=?, token='' WHERE node_id=?`, SlotFailed, code, nodeID)
	return err
}

// ExpireSlotGrants fails the pending grants whose join token ran out and clears their stored token.
func (s *Store) ExpireSlotGrants(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE slot_grants SET state=?, error=?, token='' WHERE state=? AND expires<=?`,
		SlotFailed, SlotErrorExpired, SlotPending, time.Now().Unix())
	return err
}

// DropSlotGrant deletes a grant and makes its join token unusable. A missing grant is not an error.
func (s *Store) DropSlotGrant(ctx context.Context, nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var hash string
	switch err = tx.QueryRowContext(ctx, `SELECT token_hash FROM slot_grants WHERE node_id=?`, nodeID).Scan(&hash); err {
	case sql.ErrNoRows:
		return nil
	case nil:
	default:
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE join_grants SET consumed=1 WHERE hash=?`, hash); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM slot_grants WHERE node_id=?`, nodeID); err != nil {
		return err
	}
	return tx.Commit()
}
