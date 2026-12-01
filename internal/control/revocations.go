package control

import (
	"context"
	"localaiserver/internal/pool"
	"sync"
	"time"
)

type deviceChecker interface {
	Active(ctx context.Context, id string) (bool, error)
}

// revocationLookupLimit bounds the store lookup. It runs on a read-only connection that a
// backup or audit append cannot block, so hitting the limit means the database is unwell.
const revocationLookupLimit = 500 * time.Millisecond

// revocations answers the pool's authorized callback on every node selection. Every
// answer comes from the store, so a revocation made by another process (the CLI) takes
// effect on the very next request; there is deliberately no positive cache. A revocation
// seen once is remembered, so the device stays denied even if a later lookup fails. A lookup
// error or timeout is reported as pool.AuthUnknown: the node is not used (fail closed) but
// queued requests are kept and the check is retried, so a transient store hiccup does not
// turn into 503s.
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

func (r *revocations) isRevoked(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.revoked[id]
}

// authorized reports whether device id is enrolled and not revoked.
func (r *revocations) authorized(store deviceChecker, id string) pool.Auth {
	if r.isRevoked(id) {
		return pool.AuthRevoked
	}
	ctx, cancel := context.WithTimeout(context.Background(), revocationLookupLimit)
	defer cancel()
	active, err := store.Active(ctx, id)
	if err != nil {
		return pool.AuthUnknown
	}
	if !active {
		r.markRevoked(id)
	}
	if !active || r.isRevoked(id) { // a concurrent markRevoked wins
		return pool.AuthRevoked
	}
	return pool.AuthYes
}
