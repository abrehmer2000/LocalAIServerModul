package store

import (
	"context"
	"time"
)

// JoinGrantValid reports whether hash names an unconsumed, unexpired join grant; nothing is consumed.
func (s *Store) JoinGrantValid(ctx context.Context, hash string) bool {
	var n int
	err := s.db.QueryRowContext(
		ctx, `SELECT count(*) FROM join_grants WHERE hash=? AND consumed=0 AND expires>?`, hash, time.Now().Unix(),
	).Scan(&n)
	return err == nil && n == 1
}
