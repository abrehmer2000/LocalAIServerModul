package control

import (
	"net/http"

	"localaiserver/internal/management"
)

// joinCheck tells an agent whether its join token is still usable, without consuming it.
func (s *Service) joinCheck(w http.ResponseWriter, r *http.Request) {
	var req management.JoinRequest
	if decode(w, r, &req) != nil || len(req.Token) != 67 {
		deny(w, 400)
		return
	}
	if !s.store.JoinGrantValid(r.Context(), TokenHash(req.Token)) {
		deny(w, 401)
		return
	}
	respond(w, 200, map[string]bool{"valid": true})
}
