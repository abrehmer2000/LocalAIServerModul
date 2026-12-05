package control

import (
	"net/http"
	"sync"

	"localaiserver/internal/apikey"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/store"
)

// keyAdmin serializes key mutations and owns the ring updated after each one.
type keyAdmin struct {
	mu   sync.Mutex
	ring *apikey.Ring
}

// SetKeyRing makes ring the live key set that admin key changes update.
func (s *Service) SetKeyRing(ring *apikey.Ring) { s.keyAdmin.ring = ring }

// allKeys lists database keys (revoked ones too) and the config keys the database does not hold.
func (s *Service) allKeys(r *http.Request) ([]apikey.Record, error) {
	db, err := s.store.Keys(r.Context())
	if err != nil {
		return nil, err
	}
	out := append([]apikey.Record{}, db...)
	known := map[string]bool{}
	for _, k := range db {
		known[k.ID], known[k.SHA256] = true, true
	}
	for _, k := range apikey.FromConfig(s.config.Keys) {
		if !known[k.ID] && !known[k.SHA256] {
			out = append(out, k)
		}
	}
	return out, nil
}

// refreshRing installs the current valid key set before the admin call answers, so a
// revocation is effective for the very next request.
func (s *Service) refreshRing(r *http.Request, revoked string) {
	ring := s.keyAdmin.ring
	if ring == nil {
		return
	}
	db, err := s.store.Keys(r.Context())
	if err != nil {
		// Fail closed: at least drop the key just revoked.
		var keep []apikey.Record
		for _, k := range ring.Records() {
			if k.ID != revoked {
				keep = append(keep, k)
			}
		}
		ring.Replace(keep)
		return
	}
	ring.Replace(apikey.Combine(apikey.FromConfig(s.config.Keys), db))
}

func (s *Service) listKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.allKeys(r)
	if err != nil {
		deny(w, 503)
		return
	}
	type view struct {
		ID      string `json:"id"`
		Owner   string `json:"owner"`
		Admin   bool   `json:"admin"`
		Source  string `json:"source"`
		Created int64  `json:"created,omitempty"`
		Revoked bool   `json:"revoked"`
	}
	out := make([]view, 0, len(keys))
	for _, k := range keys {
		out = append(out, view{ID: k.ID, Owner: k.Owner, Admin: k.Admin, Source: k.Source, Created: k.Created, Revoked: k.Revoked})
	}
	respond(w, 200, map[string]any{"keys": out})
}

func (s *Service) createKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Owner string `json:"owner"`
		Admin bool   `json:"admin"`
	}
	if decode(w, r, &in) != nil || !config.ValidID(in.Owner) {
		respond(w, 400, map[string]string{"error": "invalid_key_request"})
		return
	}
	plain, hash, err := apikey.New()
	if err != nil {
		deny(w, 503)
		return
	}
	id := "key-" + plain[len(apikey.Prefix):len(apikey.Prefix)+8]
	if in.Admin {
		id = "admin-" + id[len("key-"):]
	}
	s.keyAdmin.mu.Lock()
	defer s.keyAdmin.mu.Unlock()
	rec := apikey.Record{ID: id, Owner: in.Owner, Admin: in.Admin, SHA256: hash}
	if s.store.CreateKey(r.Context(), rec, event.FromContext(r.Context()).Actor) != nil {
		deny(w, 503)
		return
	}
	s.refreshRing(r, "")
	respond(w, 201, map[string]string{"id": id, "key": plain})
}

func (s *Service) revokeKey(w http.ResponseWriter, r *http.Request) {
	s.keyAdmin.mu.Lock()
	defer s.keyAdmin.mu.Unlock()
	keys, err := s.allKeys(r)
	if err != nil {
		deny(w, 503)
		return
	}
	id := r.PathValue("id")
	if code, status := revokeRefusal(keys, id); code != "" {
		respond(w, status, map[string]string{"error": code})
		return
	}
	switch err = s.store.RevokeKey(r.Context(), id, event.FromContext(r.Context()).Actor); err {
	case nil:
	case store.ErrKeyNotFound:
		respond(w, 404, map[string]string{"error": "key_not_found"})
		return
	default:
		deny(w, 503)
		return
	}
	s.refreshRing(r, id)
	// After the ring refresh, so no new waiter of this key can be admitted; running requests finish.
	if s.pool != nil {
		s.pool.DropKey(id)
	}
	respond(w, 200, map[string]string{"id": id, "status": "revoked"})
}

// revokeRefusal returns the error code and status that forbid revoking id, or "" if allowed.
func revokeRefusal(keys []apikey.Record, id string) (string, int) {
	var target *apikey.Record
	admins := 0
	for i, k := range keys {
		if k.ID == id {
			target = &keys[i]
		}
		if k.Admin && !k.Revoked {
			admins++
		}
	}
	switch {
	case target == nil || target.Revoked:
		return "key_not_found", 404
	case target.Source == apikey.SourceConfig:
		return "key_managed_by_config", 409
	case target.Admin && admins <= 1:
		return "last_admin_key", 409
	}
	return "", 0
}
