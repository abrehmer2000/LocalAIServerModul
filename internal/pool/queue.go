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
//
// Fairness is two-level round-robin: across API keys first, then across users within a
// key. Each key may hold at most queue_max_per_key waiters per model; further requests
// of that key get ErrQueueFull while other keys are unaffected.
type Request struct {
	Key   string // API key identity (fairness level 1, per-key admission limit)
	User  string // end user within the key (fairness level 2); may be empty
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
	release func(Outcome)
	granted bool
	err     error     // set instead of a grant when the waiter is failed (ErrContextTooLarge, ErrUnavailable)
	req     Request   // req.Key / req.User / req.Class (normalised) place it in the queue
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

// classQueue holds the waiters of one class in two-level round-robin: first across API
// keys, then across the users of a key, FIFO per user. A rotating X-User-ID therefore
// never earns a key more turns than its other users, and many keys share turns equally.
type classQueue struct {
	order []string // keys with waiters, in rotation order
	keys  map[string]*keyQueue
}

type keyQueue struct {
	order  []string // users with waiters, in rotation order
	byUser map[string][]*waiter
}

type modelQueue struct {
	class  [2]classQueue
	n      int
	perKey map[string]int // queued waiters per API key (both classes)
	timer  *time.Timer    // single wake-up per model, armed to the next node state change
	// unknown is set by dispatch while some replica's authorization could not be determined;
	// the timer then retries after authRetry.
	unknown bool
}

// armLocked (re)arms the model's single wake-up timer while waiters exist. Only a
// failedUntil or lease expiry can change a node without another event (release, heartbeat and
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
	if q.unknown {
		d = authRetry
	}
	for _, n := range p.nodes {
		if n.Config.Model == model && n.failedUntil.After(now) {
			if r := n.failedUntil.Sub(now) + time.Millisecond; r < d {
				d = r
			}
		}
	}
	for _, n := range p.nodes {
		if n.Config.Model == model && n.dynamic && n.ready && n.leaseUntil.After(now) {
			if r := n.leaseUntil.Sub(now) + time.Millisecond; r < d {
				d = r // a lease expiry can make the model unavailable without any event
			}
		}
	}
	q.timer = time.AfterFunc(d, func() { p.dispatch(model) })
}

// eligibleLocked reports whether any replica of model could ever serve: static nodes
// always, dynamic nodes only when ready, leased and not revoked (an unknown answer counts
// as eligible: the lookup is retried, queued waiters are kept). Busy or briefly failed
// nodes still count as eligible.
func (p *Pool) eligibleLocked(model string, allowed map[*Node]Auth) bool {
	now := time.Now()
	for _, n := range p.nodes {
		if n.Config.Model != model {
			continue
		}
		if !n.dynamic || (n.ready && now.Before(n.leaseUntil) && allowed[n] != AuthRevoked) {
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

func (c *classQueue) push(w *waiter) {
	if c.keys == nil {
		c.keys = map[string]*keyQueue{}
	}
	kq := c.keys[w.req.Key]
	if kq == nil {
		kq = &keyQueue{byUser: map[string][]*waiter{}}
		c.keys[w.req.Key] = kq
		c.order = append(c.order, w.req.Key)
	}
	if len(kq.byUser[w.req.User]) == 0 {
		kq.order = append(kq.order, w.req.User)
	}
	kq.byUser[w.req.User] = append(kq.byUser[w.req.User], w)
}

// remove deletes w without changing the rotation of the others.
func (c *classQueue) remove(w *waiter) bool {
	kq := c.keys[w.req.Key]
	if kq == nil {
		return false
	}
	list := kq.byUser[w.req.User]
	for i, x := range list {
		if x != w {
			continue
		}
		if len(list) == 1 {
			delete(kq.byUser, w.req.User)
			kq.order = dropString(kq.order, w.req.User)
			if len(kq.order) == 0 {
				delete(c.keys, w.req.Key)
				c.order = dropString(c.order, w.req.Key)
			}
		} else {
			kq.byUser[w.req.User] = append(list[:i:i], list[i+1:]...)
		}
		return true
	}
	return false
}

// take removes a granted waiter and rotates its key and user to the back of their
// rotations, so the next grant goes to the next key / user.
func (c *classQueue) take(w *waiter) {
	if !c.remove(w) {
		return
	}
	if kq := c.keys[w.req.Key]; kq != nil {
		c.order = append(dropString(c.order, w.req.Key), w.req.Key)
		if len(kq.byUser[w.req.User]) > 0 {
			kq.order = append(dropString(kq.order, w.req.User), w.req.User)
		}
	}
}

func dropString(s []string, v string) []string {
	for i, o := range s {
		if o == v {
			return append(s[:i:i], s[i+1:]...)
		}
	}
	return s
}

// add enqueues w; remove drops it (abandon, failure); take hands it a slot.
func (q *modelQueue) add(w *waiter) {
	q.class[w.req.Class].push(w)
	q.n++
	if q.perKey == nil {
		q.perKey = map[string]int{}
	}
	q.perKey[w.req.Key]++
}

func (q *modelQueue) forget(w *waiter) {
	q.n--
	if q.perKey[w.req.Key]--; q.perKey[w.req.Key] <= 0 {
		delete(q.perKey, w.req.Key)
	}
}

func (q *modelQueue) remove(w *waiter) bool {
	if !q.class[w.req.Class].remove(w) {
		return false
	}
	q.forget(w)
	return true
}

func (q *modelQueue) take(w *waiter) {
	q.class[w.req.Class].take(w)
	q.forget(w)
}

// SetQueueLimits sets the per-model queue bound and the maximum wait time.
// Zero values fall back to the single documented fallback in pool.go.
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

// SetQueueKeyLimit bounds the waiters one API key may hold per model queue (config
// queue_max_per_key); config.Load owns the default. Zero (never set) means no per-key
// bound beyond the total queue size.
func (p *Pool) SetQueueKeyLimit(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.maxPerKey = n
}

// keyLimitLocked is the effective per-key queue bound.
func (p *Pool) keyLimitLocked() int {
	if p.maxPerKey > 0 {
		return min(p.maxPerKey, p.maxQueue)
	}
	return p.maxQueue
}

// Recheck re-evaluates every queued model (authorization, leases, capacity); callers
// invoke it after an out-of-band change such as a revocation so affected waiters fail
// or proceed at once instead of at the next safety tick.
func (p *Pool) Recheck() {
	p.mu.Lock()
	models := make([]string, 0, len(p.queues))
	for m, q := range p.queues {
		if q.n > 0 {
			models = append(models, m)
		}
	}
	p.mu.Unlock()
	for _, m := range models {
		p.dispatch(m)
	}
}

func (p *Pool) queuedLocked(model string) int {
	if q := p.queues[model]; q != nil {
		return q.n
	}
	return 0
}

// scanLocked lists waiters in fairness order: Interactive before Background, keys in
// round-robin rotation over keys, then users, FIFO within a user.
func (q *modelQueue) scanLocked() []*waiter {
	ws := make([]*waiter, 0, q.n)
	for cl := range q.class {
		c := &q.class[cl]
		for _, k := range c.order {
			kq := c.keys[k]
			for _, u := range kq.order {
				ws = append(ws, kq.byUser[u]...)
			}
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
		q.remove(w)
		w.err = ErrContextTooLarge
		close(w.ready)
	}
	p.armLocked(model, q)
}

// failAllLocked fails every queued waiter of model with err; p.mu must be held.
func (p *Pool) failAllLocked(model string, q *modelQueue, err error) {
	for _, w := range q.scanLocked() {
		q.remove(w)
		w.err = err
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
	allowed := p.authorizedSnapshot(model, "")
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
func (p *Pool) dispatchLocked(model string, allowed map[*Node]Auth) {
	q := p.queues[model]
	if q == nil {
		return
	}
	q.unknown = false
	for _, n := range p.nodes {
		if n.Config.Model == model && n.dynamic && n.ready && allowed[n] == AuthUnknown {
			q.unknown = true
		}
	}
	defer p.armLocked(model, q)
	if q.n > 0 && !p.eligibleLocked(model, allowed) {
		// The last eligible replica disappeared (lease expiry, not ready, revoked):
		// waiting cannot help, fail the queue now instead of at MaxWait.
		p.failAllLocked(model, q, ErrUnavailable)
		return
	}
	var reserved [2]map[*Node]bool
	var isRes map[*waiter]bool
	build := true
	for q.n > 0 {
		ws := q.scanLocked()
		if build {
			build = false
			reserved, isRes = p.reservedNodesLocked(model, ws)
		}
		granted := -1
		var node *Node
		var release func(Outcome)
		for i, w := range ws {
			var excl map[*Node]bool
			if !isRes[w] {
				excl = reserved[w.req.Class]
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
		q.take(w)
		w.node, w.release, w.granted = node, release, true
		close(w.ready)
		build = isRes[w]
	}
}

// reservedNodesLocked finds the reserved waiters of ws (skipped too often or waiting
// too long) and the nodes they could use: reserved[cl] holds the nodes usable by
// reserved waiters of class <= cl. p.mu must be held.
func (p *Pool) reservedNodesLocked(model string, ws []*waiter) (reserved [2]map[*Node]bool, isRes map[*waiter]bool) {
	isRes = map[*waiter]bool{}
	now, age := time.Now(), p.reserveAfterAge()
	for _, w := range ws {
		if w.skips <= reserveAfterSkips && now.Sub(w.since) <= age {
			continue
		}
		isRes[w] = true
		for cl := w.req.Class; cl <= Background; cl++ {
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
	return reserved, isRes
}

// AcquireWait reserves a slot, queueing fairly when the model is at capacity.
func (p *Pool) AcquireWait(ctx context.Context, model string, req Request) (*Node, func(Outcome), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if req.Class != Background {
		req.Class = Interactive
	}
	allowed := p.authorizedSnapshot(model, "")
	p.mu.Lock()
	q := p.queues[model]
	if q == nil {
		q = &modelQueue{}
		p.queues[model] = q
	}
	// A newcomer may skip the queue only if nobody of equal or higher priority is waiting.
	blocked := len(q.class[Interactive].order) > 0
	if req.Class == Background {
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
		p.mu.Unlock()
		return nil, nil, ErrUnavailable
	}
	if q.n >= p.maxQueue || q.perKey[req.Key] >= p.keyLimitLocked() {
		p.mu.Unlock()
		return nil, nil, ErrQueueFull
	}
	w := &waiter{ready: make(chan struct{}), req: req, since: time.Now()}
	q.add(w)
	// Blocked newcomers must not wait for the next release/timer: a free node that fits
	// them may exist even though a higher-priority waiter is queued for another node.
	p.dispatchLocked(model, allowed)
	wait := p.maxWait
	p.mu.Unlock()

	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	select {
	case <-w.ready:
		if w.err != nil {
			return nil, nil, w.err
		}
		return w.node, w.release, nil
	case <-ctx.Done():
		return p.abandon(model, w, ctx.Err())
	case <-timeout.C:
		return p.abandon(model, w, ErrWaitTimeout)
	}
}

// abandon removes a waiter; if a slot was already handed to it, the slot is returned.
func (p *Pool) abandon(model string, w *waiter, cause error) (*Node, func(Outcome), error) {
	p.mu.Lock()
	if w.granted {
		p.mu.Unlock()
		w.release(OutcomeNeutral) // the slot was never used: no verdict on the node
		return nil, nil, cause
	}
	if q := p.queues[model]; q != nil && q.remove(w) {
		p.armLocked(model, q)
	}
	p.mu.Unlock()
	return nil, nil, cause
}
