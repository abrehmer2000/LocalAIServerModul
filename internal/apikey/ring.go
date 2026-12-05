package apikey

import (
	"crypto/subtle"
	"encoding/hex"
	"sync/atomic"
	"time"

	"localaiserver/internal/config"
)

// Key sources: config keys are read-only, db keys are managed through the admin API.
const (
	SourceConfig = "config"
	SourceDB     = "db"
)

// reloadInterval bounds how often a failed lookup may trigger a reload from storage.
const reloadInterval = time.Second

// Record is one API key as stored: only its hash, never the secret.
type Record struct {
	ID      string
	Owner   string
	Admin   bool
	Source  string
	SHA256  string
	Created int64
	Revoked bool
}

// FromConfig converts configuration keys; the owner of a config key is its ID.
func FromConfig(keys []config.Key) []Record {
	out := make([]Record, 0, len(keys))
	for _, k := range keys {
		out = append(out, Record{ID: k.ID, Owner: k.ID, Admin: k.Admin, Source: SourceConfig, SHA256: k.SHA256})
	}
	return out
}

// Combine returns the usable keys: non-revoked database keys plus configuration keys the
// database does not know yet. A database row, even a revoked one, wins so revocation sticks.
func Combine(cfg, db []Record) []Record {
	known := map[string]bool{}
	out := make([]Record, 0, len(cfg)+len(db))
	for _, r := range db {
		known[r.ID], known[r.SHA256] = true, true
		if !r.Revoked {
			out = append(out, r)
		}
	}
	for _, r := range cfg {
		if !known[r.ID] && !known[r.SHA256] {
			out = append(out, r)
		}
	}
	return out
}

type entry struct {
	rec  Record
	hash []byte
}

// Ring is the live set of valid keys; Replace swaps it atomically so revocation is immediate.
type Ring struct {
	entries  atomic.Pointer[[]entry]
	reload   atomic.Pointer[func() []Record]
	lastLoad atomic.Int64
}

// NewRing returns a ring holding keys.
func NewRing(keys []Record) *Ring {
	r := &Ring{}
	r.Replace(keys)
	return r
}

// Replace installs keys as the complete valid set; revoked records are dropped.
func (r *Ring) Replace(keys []Record) {
	list := make([]entry, 0, len(keys))
	for _, k := range keys {
		if h, err := hex.DecodeString(k.SHA256); err == nil && len(h) == 32 && !k.Revoked {
			list = append(list, entry{rec: k, hash: h})
		}
	}
	r.entries.Store(&list)
}

// SetReloader sets a function that reloads the keys when a lookup fails, so keys another
// process wrote to the database work without a restart. Reloads are rate limited.
func (r *Ring) SetReloader(f func() []Record) { r.reload.Store(&f) }

// Records returns the current valid keys.
func (r *Ring) Records() []Record {
	list := *r.entries.Load()
	out := make([]Record, len(list))
	for i, e := range list {
		out[i] = e.rec
	}
	return out
}

// ByID returns the valid (not revoked) key with this ID.
func (r *Ring) ByID(id string) (Record, bool) {
	for _, e := range *r.entries.Load() {
		if e.rec.ID == id {
			return e.rec, true
		}
	}
	return Record{}, false
}

// Lookup resolves a key hash; it compares against every key so timing does not reveal the match.
func (r *Ring) Lookup(sum [32]byte) (Record, bool) {
	if rec, ok := r.find(sum); ok {
		return rec, true
	}
	f := r.reload.Load()
	now := time.Now().UnixNano()
	last := r.lastLoad.Load()
	if f == nil || now-last < int64(reloadInterval) || !r.lastLoad.CompareAndSwap(last, now) {
		return Record{}, false
	}
	r.Replace((*f)())
	return r.find(sum)
}

func (r *Ring) find(sum [32]byte) (Record, bool) {
	var found Record
	ok := false
	for _, e := range *r.entries.Load() {
		if subtle.ConstantTimeCompare(sum[:], e.hash) == 1 {
			found, ok = e.rec, true
		}
	}
	return found, ok
}
