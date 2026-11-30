package pool

import (
	"context"
	"errors"
	"time"
)

// Class is the scheduling class of a queued request.
type Class int

const (
	Interactive Class = iota
	Background
)

// Request describes who is asking for a slot.
type Request struct {
	Key   string
	Class Class
}

var (
	ErrQueueFull   = errors.New("model queue full")
	ErrWaitTimeout = errors.New("timed out waiting for model capacity")
)

type waiter struct {
	ready   chan struct{} // closed on grant
	node    *Node
	release func(bool)
	granted bool
}

// classQueue holds waiters of one class, round-robin across keys.
type classQueue struct {
	order []string // keys with waiters, in rotation order
	byKey map[string][]*waiter
}

type modelQueue struct {
	class [2]classQueue
	n     int
}

func (c *classQueue) push(key string, w *waiter) {
	if c.byKey == nil {
		c.byKey = map[string][]*waiter{}
	}
	if len(c.byKey[key]) == 0 {
		c.order = append(c.order, key)
	}
	c.byKey[key] = append(c.byKey[key], w)
}

// peek returns the next waiter and its key without removing it.
func (c *classQueue) peek() (string, *waiter) {
	if len(c.order) == 0 {
		return "", nil
	}
	k := c.order[0]
	return k, c.byKey[k][0]
}

// pop removes the head waiter of key k and rotates k to the back of the order.
func (c *classQueue) pop(k string) {
	c.byKey[k] = c.byKey[k][1:]
	again := len(c.byKey[k]) > 0
	c.dropKey(k)
	if again {
		c.order = append(c.order, k)
	}
}

// dropKey removes k from the rotation (and its entry once it has no waiters).
func (c *classQueue) dropKey(k string) {
	for i, o := range c.order {
		if o == k {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	if len(c.byKey[k]) == 0 {
		delete(c.byKey, k)
	}
}

func (c *classQueue) remove(k string, w *waiter) bool {
	list := c.byKey[k]
	for i, x := range list {
		if x == w {
			c.byKey[k] = append(list[:i:i], list[i+1:]...)
			if len(c.byKey[k]) == 0 {
				c.dropKey(k)
			}
			return true
		}
	}
	return false
}

// SetQueueLimits sets the per-model queue bound and the maximum wait time.
func (p *Pool) SetQueueLimits(max int, wait time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.maxQueue, p.maxWait = max, wait
}

func (p *Pool) queuedLocked(model string) int {
	if q := p.queues[model]; q != nil {
		return q.n
	}
	return 0
}

// SetCapacity changes a node's capacity and wakes waiters.
func (p *Pool) SetCapacity(id string, capacity int) bool {
	p.mu.Lock()
	var model string
	found := false
	for _, n := range p.nodes {
		if n.Config.ID == id {
			n.Config.Capacity, model, found = capacity, n.Config.Model, true
			break
		}
	}
	p.mu.Unlock()
	if found {
		p.dispatch(model)
	}
	return found
}

// dispatch hands free slots to queued waiters: Interactive first, round-robin across keys.
func (p *Pool) dispatch(model string) {
	p.mu.Lock()
	q := p.queues[model]
	empty := q == nil || q.n == 0
	p.mu.Unlock()
	if empty {
		return
	}
	allowed := p.authorizedSnapshot()
	p.mu.Lock()
	defer p.mu.Unlock()
	for q.n > 0 {
		cls := &q.class[Interactive]
		k, w := cls.peek()
		if w == nil {
			cls = &q.class[Background]
			k, w = cls.peek()
		}
		node, release := p.pickLocked(model, "", allowed)
		if node == nil {
			return
		}
		cls.pop(k)
		q.n--
		w.node, w.release, w.granted = node, release, true
		close(w.ready)
	}
}

// AcquireWait reserves a slot, queueing fairly when the model is at capacity.
func (p *Pool) AcquireWait(ctx context.Context, model string, req Request) (*Node, func(bool), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	cl := req.Class
	if cl != Background {
		cl = Interactive
	}
	allowed := p.authorizedSnapshot()
	p.mu.Lock()
	q := p.queues[model]
	if q == nil {
		q = &modelQueue{}
		p.queues[model] = q
	}
	// A newcomer may skip the queue only if nobody of equal or higher priority is waiting.
	blocked := len(q.class[Interactive].order) > 0
	if cl == Background {
		blocked = q.n > 0
	}
	if !blocked {
		if n, rel := p.pickLocked(model, "", allowed); n != nil {
			p.mu.Unlock()
			return n, rel, nil
		}
	}
	if q.n >= p.maxQueue {
		p.mu.Unlock()
		return nil, nil, ErrQueueFull
	}
	w := &waiter{ready: make(chan struct{})}
	q.class[cl].push(req.Key, w)
	q.n++
	wait := p.maxWait
	p.mu.Unlock()

	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	tick := time.NewTicker(500 * time.Millisecond) // fallback for failedUntil expiry
	defer tick.Stop()
	for {
		select {
		case <-w.ready:
			return w.node, w.release, nil
		case <-tick.C:
			p.dispatch(model)
		case <-ctx.Done():
			return p.abandon(model, cl, req.Key, w, ctx.Err())
		case <-timeout.C:
			return p.abandon(model, cl, req.Key, w, ErrWaitTimeout)
		}
	}
}

// abandon removes a waiter; if a slot was already handed to it, the slot is returned.
func (p *Pool) abandon(model string, cl Class, key string, w *waiter, cause error) (*Node, func(bool), error) {
	p.mu.Lock()
	if w.granted {
		p.mu.Unlock()
		w.release(false)
		return nil, nil, cause
	}
	if q := p.queues[model]; q != nil && q.class[cl].remove(key, w) {
		q.n--
	}
	p.mu.Unlock()
	return nil, nil, cause
}
