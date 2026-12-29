package pool

// Capabilities summarizes all nodes of one model for a client that plans its requests.
type Capabilities struct {
	Model          string `json:"model"`
	State          string `json:"state"` // "ready" or "unavailable"
	Vision         bool   `json:"vision"`
	Revision       string `json:"revision"`
	ContextPerSlot int    `json:"context_per_slot"` // the largest reported context; 0 = unknown
	SlotsTotal     int    `json:"slots_total"`
	SlotsFree      int    `json:"slots_free"`
	SlotsActive    int    `json:"slots_active"`
	Queued         int    `json:"queue_length"`
}

// Capabilities reports what the nodes of model can do. Vision stays true while a node that takes images restarts:
// image requests then get a retryable 503 instead of being dropped for good (see KnowsVision).
func (p *Pool) Capabilities(model string) Capabilities {
	c := Capabilities{Model: model, State: "unavailable", Vision: p.KnowsVision(model), Revision: p.revision(model)}
	for _, n := range p.Snapshot() {
		if n.Model != model {
			continue
		}
		c.SlotsTotal += n.Capacity
		c.SlotsActive += n.Active
		c.ContextPerSlot = max(c.ContextPerSlot, n.CtxPerSlot)
		c.Queued = n.Queued // counted per model, so every node reports the same number
		if n.State != "unavailable" {
			c.State = "ready"
			c.SlotsFree += max(0, n.Capacity-n.Active)
		}
	}
	return c
}

// revision is the model revision; all replicas of an alias share it.
func (p *Pool) revision(model string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.Model == model {
			return n.Config.Revision
		}
	}
	return ""
}
