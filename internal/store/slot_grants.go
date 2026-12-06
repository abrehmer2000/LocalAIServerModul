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

// NodeDemand is a stored on-demand choice for a node that has no plan yet.
type NodeDemand struct {
	OnDemand    bool `json:"on_demand"`
	IdleSeconds int  `json:"idle_seconds"`
}

// PutNodeDemand stores the on-demand choice for a node, replacing an earlier one.
func (s *Store) PutNodeDemand(ctx context.Context, nodeID string, d NodeDemand) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO node_demand(node_id,on_demand,idle_seconds) VALUES(?,?,?)
 ON CONFLICT(node_id) DO UPDATE SET on_demand=excluded.on_demand, idle_seconds=excluded.idle_seconds`, nodeID, d.OnDemand, d.IdleSeconds)
	return err
}

// NodeDemands returns the stored choices by node id.
func (s *Store) NodeDemands(ctx context.Context) (map[string]NodeDemand, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id,on_demand,idle_seconds FROM node_demand`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]NodeDemand{}
	for rows.Next() {
		var id string
		var d NodeDemand
		if err = rows.Scan(&id, &d.OnDemand, &d.IdleSeconds); err != nil {
			return nil, err
		}
		out[id] = d
	}
	return out, rows.Err()
}

// DropNodeDemand forgets the choice of a node. A missing choice is not an error.
func (s *Store) DropNodeDemand(ctx context.Context, nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM node_demand WHERE node_id=?`, nodeID)
	return err
}

// PutSlotStart remembers that the slot device nodeID starts its model as soon as it has joined (approve: see Plan).
func (s *Store) PutSlotStart(ctx context.Context, nodeID, approve string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO slot_starts(node_id,approve) VALUES(?,?)
 ON CONFLICT(node_id) DO UPDATE SET approve=excluded.approve`, nodeID, approve)
	return err
}

// SlotStarts returns the pending automatic starts (node id -> approved file hash).
func (s *Store) SlotStarts(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id,approve FROM slot_starts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, approve string
		if err = rows.Scan(&id, &approve); err != nil {
			return nil, err
		}
		out[id] = approve
	}
	return out, rows.Err()
}

// DropSlotStart forgets a pending start. A missing one is not an error.
func (s *Store) DropSlotStart(ctx context.Context, nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM slot_starts WHERE node_id=?`, nodeID)
	return err
}
