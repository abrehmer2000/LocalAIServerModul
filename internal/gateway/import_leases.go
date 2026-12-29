package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

const (
	defaultImportLease = 120 * time.Second
	maxLeaseBody       = 1024
)

// leaseStore is the part of the store that coordinates imports; an Auditor without it offers no leases.
type leaseStore interface {
	CreateImportLease(ctx context.Context, id, keyID string, ttl time.Duration, e event.Event) error
	RenewImportLease(ctx context.Context, id, keyID string, ttl time.Duration) error
	ReleaseImportLease(ctx context.Context, id, keyID string, e event.Event) (bool, error)
}

// leaseRequest authenticates a lease call and checks its lease ID ("" for a new lease).
func (g *Gateway) leaseRequest(w http.ResponseWriter, r *http.Request) (e event.Event, leases leaseStore, ok bool) {
	if e, ok = g.identify(w, r); !ok {
		return e, nil, false
	}
	if leases, ok = g.audit.(leaseStore); !ok {
		g.reject(w, e, 404, "not_found", "Diese Zentrale koordiniert keine Importe")
		return e, nil, false
	}
	if id := r.PathValue("id"); id != "" && !config.ValidID(id) {
		g.reject(w, e, 400, "invalid_request", "Ungültige Kennung der Import-Reservierung")
		return e, nil, false
	}
	return e, leases, true
}

// leaseTTL reads the optional body {"ttl_seconds": n}.
func (g *Gateway) leaseTTL(w http.ResponseWriter, r *http.Request, e event.Event) (time.Duration, bool) {
	var in struct {
		Seconds *int `json:"ttl_seconds"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLeaseBody)).Decode(&in)
	if errors.Is(err, io.EOF) || err == nil && in.Seconds == nil {
		return defaultImportLease, true
	}
	if err != nil || *in.Seconds < int(management.MinImportLease/time.Second) || *in.Seconds > int(management.MaxImportLease/time.Second) {
		g.rejectWith(paramWriter("ttl_seconds"), w, e, 400, "invalid_request", "ttl_seconds muss zwischen 1 und 300 liegen")
		return 0, false
	}
	return time.Duration(*in.Seconds) * time.Second, true
}

func (g *Gateway) createImportLease(w http.ResponseWriter, r *http.Request) {
	e, leases, ok := g.leaseRequest(w, r)
	if !ok {
		return
	}
	ttl, ok := g.leaseTTL(w, r, e)
	if !ok {
		return
	}
	id := newID()
	if err := leases.CreateImportLease(r.Context(), id, e.KeyID, ttl, e); err != nil {
		g.leaseFailed(w, e, err)
		return
	}
	writeLease(w, id, ttl)
}

func (g *Gateway) renewImportLease(w http.ResponseWriter, r *http.Request) {
	e, leases, ok := g.leaseRequest(w, r)
	if !ok {
		return
	}
	ttl, ok := g.leaseTTL(w, r, e)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := leases.RenewImportLease(r.Context(), id, e.KeyID, ttl); err != nil {
		g.leaseFailed(w, e, err)
		return
	}
	writeLease(w, id, ttl)
}

func (g *Gateway) releaseImportLease(w http.ResponseWriter, r *http.Request) {
	e, leases, ok := g.leaseRequest(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	released, err := leases.ReleaseImportLease(r.Context(), id, e.KeyID, e)
	if err != nil {
		g.leaseFailed(w, e, err)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "released": released})
}

func writeLease(w http.ResponseWriter, id string, ttl time.Duration) {
	writeJSON(w, 200, map[string]any{"id": id, "ttl_seconds": int(ttl / time.Second), "released": false})
}

func (g *Gateway) leaseFailed(w http.ResponseWriter, e event.Event, err error) {
	switch {
	case errors.Is(err, management.ErrLeaseUnknown):
		g.reject(w, e, 404, "import_lease_not_found", "Diese Import-Reservierung gibt es nicht (mehr)")
	case errors.Is(err, management.ErrLeaseLimit):
		w.Header().Set("Retry-After", retryAfterUnavailable)
		g.reject(w, e, 429, "too_many_import_leases", "Zu viele offene Import-Reservierungen dieses Schlüssels")
	default:
		w.Header().Set("Retry-After", retryAfterUnavailable)
		g.reject(w, e, 503, "internal_error", "Die Import-Reservierung konnte nicht gespeichert werden")
	}
}
