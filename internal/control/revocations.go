package control

import (
	"context"
	"sync"
)

type deviceChecker interface {
	Active(ctx context.Context, id string) (bool, error)
}

// revocations answers the pool's authorized callback. Every check is an indexed point
// lookup in the store (never a full device-table read), so a revocation made by another
// process such as the CLI takes effect on the next node selection. Revocations seen once
// are remembered so a revoked device never becomes authorized again, even if a later
// read fails.
type revocations struct {
	mu      sync.Mutex
	revoked map[string]bool
}

func (r *revocations) markRevoked(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revoked == nil {
		r.revoked = map[string]bool{}
	}
	r.revoked[id] = true
}

// authorized reports whether device id is enrolled and not revoked. A failed read is
// treated as unauthorized.
func (r *revocations) authorized(store deviceChecker, id string) bool {
	r.mu.Lock()
	known := r.revoked[id]
	r.mu.Unlock()
	if known {
		return false
	}
	active, err := store.Active(context.Background(), id)
	if err != nil {
		return false
	}
	if !active {
		r.markRevoked(id)
	}
	return active
}
