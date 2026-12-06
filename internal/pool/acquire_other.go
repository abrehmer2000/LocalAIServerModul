package pool

// AcquireOther reserves a slot on a node of model other than skip without queueing; nil when
// there is none. The gateway uses it for the single re-route away from a node that is still loading.
func (p *Pool) AcquireOther(model string, req Request, skip *Node) (*Node, func(Outcome)) {
	allowed := p.authorizedSnapshot(model, "")
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pickLocked(model, "", allowed, req, map[*Node]bool{skip: true})
}
