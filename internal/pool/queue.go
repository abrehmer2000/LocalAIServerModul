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
	// Affinity identifies a conversation prefix (e.g. a hash of system prompt and first
	// messages). Requests with equal affinity prefer the same node to reuse its prompt cache.
	Affinity string
	// PromptTokens is an estimate of the request's context need; 0 = unknown.
	PromptTokens int
}

var (
	ErrQueueFull   = errors.New("model queue full")
	ErrWaitTimeout = errors.New("timed out waiting for model capacity")
	// ErrUnavailable means no replica of the model is ready, authorized and leased, so
	// waiting cannot help; callers answer 503 immediately instead of queueing.
	ErrUnavailable = errors.New("model has no available replica")
	// ErrContextTooLarge means the prompt exceeds the per-slot context of every replica.
	ErrContextTooLarge = errors.New("prompt exceeds the context size of every replica")
)

type waiter struct {
	ready   chan struct{} // closed on grant
	node    *Node
	release func(bool)
	granted bool
	err     error // set instead of a grant when the waiter is failed (ErrContextTooLarge)
	key     string
	class   Class
	req     Request
	since   time.Time // enqueue time, for reservation by age
	skips   int       // dispatches that granted a later waiter while this one was passed over
}

const (
	reserveAfterSkips = 8
	// maxReserveAfterAge caps the age-based reservation threshold.
	maxReserveAfterAge = 10 * time.Second
)

// reserveAfterAge is how long a waiter may be passed over before it is reserved a
// node. It is relative to the queue's MaxWait: a waiter must become protected early
// enough (a quarter of its budget) that it can still be served before timing out, but
// never later than 10s so large prompts are not starved on long-wait configurations.
// Caller holds p.mu.
func (p *Pool) reserveAfterAge() time.Duration {
	return min(maxReserveAfterAge, p.maxWait/4)
}

// classQueue holds waiters of one class, round-robin across keys.
type classQueue struct {
	order []string // keys with waiters, in rotation order
	byKey map[string][]*waiter
}

type modelQueue struct {
	class [2]classQueue
	n     int
	timer *time.Timer // single wake-up per model, armed to the next failedUntil expiry
}

// armLocked (re)arms the model's single wake-up timer while waiters exist. Only a
// failedUntil expiry can free a node without another event (release, heartbeat and
// SetCapacity all dispatch directly); a slow safety tick covers anything else.
func (p *Pool) armLocked(model string, q *modelQueue) {
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	if q.n == 0 {
		return
	}
	now := time.Now()
	d := 5 * time.Second
	for _, n := range p.nodes {
		if n.Config.Model == model && n.failedUntil.After(now) {
			if r := n.failedUntil.Sub(now) + time.Millisecond; r < d {
				d = r
			}
		}
	}
	q.timer = time.AfterFunc(d, func() { p.dispatch(model) })
}

// eligibleLocked reports whether any replica of model could ever serve: static nodes
// always, dynamic nodes only when ready, leased and authorized. Busy or briefly failed
// nodes still count as eligible.
func (p *Pool) eligibleLocked(model string, allowed map[*Node]bool) bool {
	now := time.Now()
	for _, n := range p.nodes {
		if n.Config.Model != model {
			continue
		}
		if !n.dynamic || (n.ready && now.Before(n.leaseUntil) && allowed[n]) {
			return true
		}
	}
	return false
}

// anyFitsLocked reports whether some replica of model could ever hold promptTokens
// (unknown context counts as fitting).
func (p *Pool) anyFitsLocked(model string, promptTokens int) bool {
	seen := false
	for _, n := range p.nodes {
		if n.Config.Model == model {
			seen = true
			if n.fits(promptTokens) {
				return true
			}
		}
	}
	return !seen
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
// Zero values fall back to a single built-in default.
func (p *Pool) SetQueueLimits(maxQueue int, wait time.Duration) {
	if maxQueue == 0 {
		maxQueue = fallbackMaxQueue
	}
	if wait == 0 {
		wait = fallbackMaxWait
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.maxQueue, p.maxWait = maxQueue, wait
}

func (p *Pool) queuedLocked(model string) int {
	if q := p.queues[model]; q != nil {
		return q.n
	}
	return 0
}

// scanLocked lists waiters in fairness order: Interactive before Background, keys in
// round-robin rotation, FIFO within a key.
func (q *modelQueue) scanLocked() []*waiter {
	ws := make([]*waiter, 0, q.n)
	for cl := range q.class {
		c := &q.class[cl]
		for _, k := range c.order {
			ws = append(ws, c.byKey[k]...)
		}
	}
	return ws
}

// failUnfitLocked fails queued waiters of model whose prompt fits no replica any more
// (SetCapacity shrank the per-slot context) with ErrContextTooLarge; p.mu must be held.
func (p *Pool) failUnfitLocked(model string) {
	q := p.queues[model]
	if q == nil || q.n == 0 {
		return
	}
	for _, w := range q.scanLocked() {
		if p.anyFitsLocked(model, w.req.PromptTokens) {
			continue
		}
		q.class[w.class].remove(w.key, w)
		q.n--
		w.err = ErrContextTooLarge
		close(w.ready)
	}
	p.armLocked(model, q)
}

// dispatch hands free slots to queued waiters.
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
	p.dispatchLocked(model, allowed)
}

// dispatchLocked grants free slots to queued waiters and re-arms the wake-up timer;
// p.mu must be held.
//
// Algorithm (no head-of-line blocking): waiters are scanned in fairness order
// (Interactive before Background, round-robin across keys, FIFO within a key) and the
// slot goes to the FIRST waiter that can use some currently free node; waiters that fit
// no free node (e.g. a prompt needing the only big-context node, which is busy) are
// skipped but stay queued, and every skipped waiter's skip counter is incremented.
// Anti-starvation: a waiter skipped more than reserveAfterSkips times or waiting longer
// than reserveAfterAge() is "reserved". A non-reserved waiter may then not take any node
// the reserved waiter could use (it fits there) of equal or higher priority class, so
// such a node is kept for it until it frees; reserved waiters themselves are never
// restricted. The reserved-node sets are built once per call and only rebuilt after a
// reserved waiter was granted. Grant and removal happen under p.mu, so cancel handoff
// (abandon checks granted under the same lock) and slot accounting are unchanged.
func (p *Pool) dispatchLocked(model string, allowed map[*Node]bool) {
	q := p.queues[model]
	if q == nil {
		return
	}
	defer p.armLocked(model, q)
	var reserved [2]map[*Node]bool // reserved[cl]: nodes usable by reserved waiters of class <= cl
	isRes := map[*waiter]bool{}
	build := true
	for q.n > 0 {
		ws := q.scanLocked()
		if build {
			build = false
			reserved, isRes = [2]map[*Node]bool{}, map[*waiter]bool{}
			now, age := time.Now(), p.reserveAfterAge()
			for _, w := range ws {
				if w.skips <= reserveAfterSkips && now.Sub(w.since) <= age {
					continue
				}
				isRes[w] = true
				for cl := w.class; cl <= Background; cl++ {
					if reserved[cl] == nil {
						reserved[cl] = map[*Node]bool{}
					}
					for _, n := range p.nodes {
						if n.Config.Model == model && n.fits(w.req.PromptTokens) {
							reserved[cl][n] = true
						}
					}
				}
			}
		}
		granted := -1
		var node *Node
		var release func(bool)
		for i, w := range ws {
			var excl map[*Node]bool
			if !isRes[w] {
				excl = reserved[w.class]
			}
			if node, release = p.pickLocked(model, "", allowed, w.req, excl); node != nil {
				granted = i
				break
			}
		}
		if granted < 0 {
			return
		}
		for _, w := range ws[:granted] {
			w.skips++
		}
		w := ws[granted]
		c := &q.class[w.class]
		if c.byKey[w.key][0] == w {
			c.pop(w.key)
		} else {
			c.remove(w.key, w)
			c.dropKey(w.key) // rotate the key to the back of the order
			if len(c.byKey[w.key]) > 0 {
				c.order = append(c.order, w.key)
			}
		}
		q.n--
		w.node, w.release, w.granted = node, release, true
		close(w.ready)
		build = isRes[w]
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
		if n, rel := p.pickLocked(model, "", allowed, req, nil); n != nil {
			p.mu.Unlock()
			return n, rel, nil
		}
	}
	if !p.anyFitsLocked(model, req.PromptTokens) {
		p.mu.Unlock()
		return nil, nil, ErrContextTooLarge
	}
	if !p.eligibleLocked(model, allowed) {
		// Waiters already queued when every replica disappears keep waiting until MaxWait.
		p.mu.Unlock()
		return nil, nil, ErrUnavailable
	}
	if q.n >= p.maxQueue {
		p.mu.Unlock()
		return nil, nil, ErrQueueFull
	}
	w := &waiter{ready: make(chan struct{}), key: req.Key, class: cl, req: req, since: time.Now()}
	q.class[cl].push(req.Key, w)
	q.n++
	// Blocked newcomers must not wait for the next release/timer: a free node that fits
	// them may exist even though a higher-priority waiter is queued for another node.
	p.dispatchLocked(model, allowed)
	wait := p.maxWait
	p.mu.Unlock()

	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	for {
		select {
		case <-w.ready:
			if w.err != nil {
				return nil, nil, w.err
			}
			return w.node, w.release, nil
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
		p.armLocked(model, q)
	}
	p.mu.Unlock()
	return nil, nil, cause
}
