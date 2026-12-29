package gateway

import "net/http"

// capabilities tells a client what a model can do before it sends work: images, slots, context and whether the
// gateway coordinates imports. Nothing is asked of the engine.
func (g *Gateway) capabilities(w http.ResponseWriter, r *http.Request) {
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	model := r.PathValue("model")
	if !g.pool.Has(model) {
		g.reject(w, e, 404, "model_not_found", g.unknownModelMsg())
		return
	}
	// Clients poll this every few seconds, so it is audited like /v1/status: once per minute, key and model.
	if g.statusDue("capabilities\x00" + e.KeyID + "\x00" + model) {
		e.Type, e.Model, e.Status = "capabilities.viewed", model, 200
		if g.append(e) != nil {
			apiError(w, 503, "audit_unavailable", "Audit-Speicher nicht verfügbar")
			return
		}
	}
	c := g.pool.Capabilities(model)
	limit := g.cfg.MaxOutputTokens
	if c.ContextPerSlot > 1 {
		limit = min(limit, c.ContextPerSlot-1)
	}
	_, leases := g.audit.(leaseStore)
	writeJSON(w, 200, map[string]any{
		"capabilities":               c,
		"import_leases":              leases,
		"max_output_tokens":          limit,
		"generation_timeout_seconds": g.cfg.TimeoutSeconds,
		"queue_wait_seconds":         g.cfg.QueueWaitSeconds,
	})
}
