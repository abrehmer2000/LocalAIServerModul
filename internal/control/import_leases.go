package control

import (
	"context"
	"net/http"

	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

// importRunning refuses a plan that would interrupt a running import: stopping or restarting a model that has been
// started. Downloads and a first start disturb nobody, and the operator can override the refusal.
func (s *Service) importRunning(ctx context.Context, nodeID string, in actionRequest) (status int, body any) {
	if in.OverrideImport || in.Action == "download" {
		return 0, nil
	}
	if plan, err := s.store.Plan(ctx, nodeID); err != nil || !startedPlan(plan) {
		return 0, nil // no plan, or a stopped model: nothing runs that an import could be using
	}
	leases, err := s.store.ImportLeases(ctx)
	if err != nil {
		return 503, rejected
	}
	if len(leases) == 0 {
		return 0, nil
	}
	return 409, map[string]string{"error": "import_running"}
}

func startedPlan(p *management.Plan) bool { return p != nil && p.Action == "start" }

func (s *Service) listImportLeases(w http.ResponseWriter, r *http.Request) {
	leases, err := s.store.ImportLeases(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	respond(w, 200, map[string]any{"import_leases": leases})
}

// clearImportLease releases the lease of an import that ended without releasing it.
func (s *Service) clearImportLease(w http.ResponseWriter, r *http.Request) {
	released, err := s.store.ReleaseImportLease(r.Context(), r.PathValue("id"), "", event.FromContext(r.Context()))
	switch {
	case err != nil:
		deny(w, 503)
	case !released:
		respond(w, 404, map[string]string{"error": "import_lease_not_found"})
	default:
		respond(w, 200, map[string]bool{"released": true})
	}
}
