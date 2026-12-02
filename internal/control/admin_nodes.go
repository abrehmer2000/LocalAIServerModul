package control

import (
	"database/sql"
	"errors"
	"net/http"

	"localaiserver/internal/config"
	"localaiserver/internal/event"
)

// setCapacity changes the slot grant of an enrolled node; the agent picks it up with its next heartbeat.
func (s *Service) setCapacity(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Capacity int `json:"capacity"`
	}
	if decode(w, r, &in) != nil {
		deny(w, 400)
		return
	}
	id := r.PathValue("id")
	devices, err := s.store.Devices(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	n := activeNode(devices, id)
	if n.ID == "" {
		deny(w, 404)
		return
	}
	n.Capacity = in.Capacity
	if config.ValidateNode(n) != nil {
		deny(w, 400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err = s.store.SetGrant(r.Context(), id, in.Capacity, event.FromContext(r.Context()).Actor); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			deny(w, 404)
		} else {
			deny(w, 503)
		}
		return
	}
	now, _ := s.pool.SetGrant(id, in.Capacity)
	s.broker.SetCapacity(id, now)
	respond(w, 200, map[string]int{"capacity": in.Capacity})
}
