package management

import (
	"errors"
	"time"
)

// Bounds of an import lease. A client renews its lease long before it runs out.
const (
	MinImportLease = time.Second
	MaxImportLease = 5 * time.Minute
	// MaxImportLeasesPerKey keeps one key from filling the table.
	MaxImportLeasesPerKey = 32
)

var (
	// ErrLeaseUnknown is returned for a lease that does not exist or belongs to another key, without saying which.
	ErrLeaseUnknown = errors.New("unknown import lease")
	// ErrLeaseLimit is returned when a key already holds MaxImportLeasesPerKey leases.
	ErrLeaseLimit = errors.New("too many import leases")
)

// ImportLease announces a running import of the key KeyID. It holds metadata only.
//
// An expired lease still counts until it is released: a client that lost its connection must not cause a
// model restart in the middle of its import. An operator can override or release it.
type ImportLease struct {
	ID      string    `json:"id"`
	KeyID   string    `json:"key_id"`
	Expires time.Time `json:"expires"`
}
