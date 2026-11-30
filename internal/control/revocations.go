package control

import (
	"context"
	"sync"
	"time"

	"localaiserver/internal/audit"
)

// revocationTTL bounds how long an out-of-process revocation (CLI) can go unnoticed;
// revocations made through the admin API take effect immediately via markRevoked.
const revocationTTL = 2 * time.Second

type deviceLister interface {
	Devices(ctx context.Context) ([]audit.Device, error)
}

// revocations caches device revocation state so the pool's authorized callback is a map
// lookup under a mutex instead of a full device-table read per dispatch.
type revocations struct {
	mu      sync.Mutex
	known   map[string]bool // device ID -> revoked
	loaded  time.Time
	reloads int // number of store reads (observable in tests)
}

func (r *revocations) markRevoked(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.known == nil {
		r.known = map[string]bool{}
	}
	r.known[id] = true
}

// invalidate forces the next lookup to re-read the store.
func (r *revocations) invalidate() {
	r.mu.Lock()
	r.loaded = time.Time{}
	r.mu.Unlock()
}

// authorized reports whether device id exists and is not revoked. Unknown state after a
// failed read is treated as unauthorized.
func (r *revocations) authorized(store deviceLister, id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.known == nil || time.Since(r.loaded) > revocationTTL {
		devices, err := store.Devices(context.Background())
		if err != nil {
			return false
		}
		r.reloads++
		fresh := make(map[string]bool, len(devices))
		for _, d := range devices {
			fresh[d.Node.ID] = d.Revoked || r.known[d.Node.ID] // never un-revoke
		}
		r.known, r.loaded = fresh, time.Now()
	}
	revoked, exists := r.known[id]
	return exists && !revoked
}
