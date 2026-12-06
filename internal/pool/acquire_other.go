package pool

// AcquireOther reserves a slot on a node of model other than skip without queueing; nil when there is none.
// The gateway uses it for the single re-route away from a node that is still loading. It follows the queue's
// admission rule: a request may only take a free slot when nobody of equal or higher priority is waiting.
func (p *Pool) AcquireOther(model string, req Request, skip *Node) (*Node, func(Outcome)) {
	if req.Class != Background {
		req.Class = Interactive
	}
	allowed := p.authorizedSnapshot(model, "")
	p.mu.Lock()
	defer p.mu.Unlock()
	if q := p.queues[model]; q != nil {
		if len(q.class[Interactive].order) > 0 || req.Class == Background && q.n > 0 {
			return nil, nil
		}
	}
	return p.pickLocked(model, "", allowed, req, map[*Node]bool{skip: true})
}
