package control

import (
	"context"
	"sync"
	"time"
)

type deviceChecker interface {
	Active(ctx context.Context, id string) (bool, error)
}

const (
	revocationCacheTTL    = time.Second            // positive results are reused this long
	revocationLookupLimit = 500 * time.Millisecond // a store lookup must answer within this
	revocationStaleTTL    = 30 * time.Second       // last positive state usable after a failed lookup
)

// revocations answers the pool's authorized callback on every dispatch. A revocation
// seen once (markRevoked, or the store saying inactive) is sticky and immediate. A
// positive answer is cached for revocationCacheTTL, so a revocation made by another
// process such as the CLI takes effect within about a second. The audit database has a
// single connection that a long backup can occupy, so the lookup is bounded by
// revocationLookupLimit; when it fails or times out the last positive answer is reused
// if younger than revocationStaleTTL, otherwise the device is denied.
type revocations struct {
	mu      sync.Mutex
	revoked map[string]bool
	okAt    map[string]time.Time // last time the store confirmed the device active
	now     func() time.Time     // test hook; nil = time.Now
}

func (r *revocations) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *revocations) markRevoked(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.markRevokedLocked(id)
}

func (r *revocations) markRevokedLocked(id string) {
	if r.revoked == nil {
		r.revoked = map[string]bool{}
	}
	r.revoked[id] = true
	delete(r.okAt, id)
}

// authorized reports whether device id is enrolled and not revoked.
func (r *revocations) authorized(store deviceChecker, id string) bool {
	r.mu.Lock()
	if r.revoked[id] {
		r.mu.Unlock()
		return false
	}
	last, seen := r.okAt[id]
	r.mu.Unlock()
	if seen && r.clock().Sub(last) < revocationCacheTTL {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), revocationLookupLimit)
	defer cancel()
	active, err := store.Active(ctx, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revoked[id] { // revoked while the lookup was running
		return false
	}
	switch {
	case err != nil:
		return seen && r.clock().Sub(last) < revocationStaleTTL
	case !active:
		r.markRevokedLocked(id)
		return false
	}
	if r.okAt == nil {
		r.okAt = map[string]time.Time{}
	}
	r.okAt[id] = r.clock()
	return true
}
