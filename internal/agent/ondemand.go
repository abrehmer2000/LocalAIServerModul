package agent

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"localaiserver/internal/management"
)

// On-demand plans keep the verified model file and start the engine with the first request. The engine stops again
// when no request ran for the plan's idle time; the slot is then in standby and holds no memory in the ledger.

const (
	defaultLoadTimeout = 10 * time.Minute // longest wait of one request for the engine to come up (cold start of big models)
	defaultIdleTick    = time.Second      // how often the idle time is checked
	defaultHealthTick  = 200 * time.Millisecond
)

// loadTimeoutEnv overrides defaultLoadTimeout (whole seconds). Like Ollama, a request waits for the model to load;
// slow disks need more than a few minutes for big models.
const loadTimeoutEnv = "KI_BASIS_LOAD_TIMEOUT_SECONDS"

func loadTimeoutFromEnv() time.Duration {
	if s, err := strconv.Atoi(os.Getenv(loadTimeoutEnv)); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return defaultLoadTimeout
}

// loadError is the reason a request could not be given an engine; Code is one of the management.Err* values.
type loadError struct{ Code string }

func (e *loadError) Error() string { return e.Code }

// demand is the on-demand state of the running plan. All fields are guarded by ModelManager.mu.
type demand struct {
	plan   management.Plan
	path   string
	ctx    context.Context // the plan's context: a load runs under it, so a cancelled request never aborts it for the others
	ttl    time.Duration
	cur    *engineLoad // nil in standby
	active int         // requests in flight
	last   time.Time   // end of the last request, or when the engine came up
	// keepUntil is the latest end of a client's keep_alive: the engine stays up at least until then.
	keepUntil time.Time
}

// unloadAt is when an idle engine stops; callers hold ModelManager.mu.
func (d *demand) unloadAt() time.Time {
	t := d.last.Add(d.ttl)
	if d.active > 0 {
		t = time.Now().Add(d.ttl)
	}
	if d.keepUntil.After(t) {
		t = d.keepUntil
	}
	return t
}

// engineLoad is one start of the engine, shared by all requests that arrive while it loads.
type engineLoad struct {
	cancel    context.CancelFunc
	ready     chan struct{} // closed when the load ended; err tells how
	err       error
	stop      chan struct{} // closed to unload the engine
	unloading bool
	gone      chan struct{} // closed when the engine has stopped and standby is reported
}

// serveOnDemand reports standby and serves loads and unloads until the plan ends.
func (m *ModelManager) serveOnDemand(ctx context.Context, p management.Plan, path string) {
	ttl := time.Duration(p.IdleSeconds) * time.Second
	if ttl <= 0 {
		ttl = management.DefaultIdleSeconds * time.Second
	}
	d := &demand{plan: p, path: path, ctx: ctx, ttl: ttl, last: time.Now()}
	m.mu.Lock()
	m.demand = d
	m.mu.Unlock()
	m.update(p.Generation, modelUpdate(p, management.StateStandby))
	tick := time.NewTicker(m.idleTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			m.demand = nil
			l := d.cur
			m.mu.Unlock()
			if l != nil {
				<-l.gone // the engine is stopped by the cancelled context
			}
			return
		case <-tick.C:
			m.unloadIfIdle(d)
		}
	}
}

// unloadIfIdle stops a loaded engine that has had no request for the idle time.
func (m *ModelManager) unloadIfIdle(d *demand) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := d.unloadable(); l != nil && !time.Now().Before(d.unloadAt()) { // memory pressure may evict earlier (evictFor)
		l.unloading = true
		close(l.stop)
	}
}

// unloadable returns the loaded engine when it runs and serves no request; ModelManager.mu must be held.
func (d *demand) unloadable() *engineLoad {
	l := d.cur
	if l == nil || l.unloading || d.active > 0 || !closed(l.ready) || l.err != nil {
		return nil
	}
	return l
}

// evictable tells when the loaded, unused engine of an on-demand plan was last used; a slot that is still loading
// or serves a request is not evictable.
func (m *ModelManager) evictable() (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.demand == nil || m.demand.unloadable() == nil {
		return time.Time{}, false
	}
	return m.demand.last, true
}

// unload stops the engine if it is still unused and no keep-alive runs, and waits until it has stopped and released
// its memory. A client's unload request must not cut short the keep-alive another client asked for.
func (m *ModelManager) unload(ctx context.Context) bool {
	m.mu.Lock()
	var l *engineLoad
	if m.demand != nil && !time.Now().Before(m.demand.keepUntil) {
		l = m.demand.unloadable()
	}
	if l == nil {
		m.mu.Unlock()
		return false
	}
	l.unloading = true
	close(l.stop)
	m.mu.Unlock()
	select {
	case <-l.gone:
		return true
	case <-ctx.Done():
		return false
	}
}

// keepActive tells whether a client's keep_alive still holds the engine.
func (m *ModelManager) keepActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.demand != nil && time.Now().Before(m.demand.keepUntil)
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// Loadable reports that an on-demand plan is in standby or loading, so the node is worth routing to although no
// engine answers yet.
func (m *ModelManager) Loadable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.demand
	return d != nil && (d.cur == nil || !closed(d.cur.ready))
}

// EnsureLoaded makes sure the engine of an on-demand plan is up, starting it when needed, and counts the caller as
// a running request until release is called. Without an on-demand plan it returns at once. A wait that ends in a
// timeout, or a load that fails, returns a *loadError; the load itself goes on for the other waiting requests.
// keepAlive (0 = none) only extends: after the request the engine stays up at least that long, capped at
// management.MaxKeepAliveSeconds. A negative keepAlive unloads the engine after the request if no other one is running
// and no client's keep-alive is still running. gatewayWait is how long the gateway still waits for the answer (0 =
// unknown): the load wait ends the margin before that so the gateway can send the request to another node.
func (m *ModelManager) EnsureLoaded(ctx context.Context, keepAlive, gatewayWait time.Duration) (release func(), err error) {
	m.mu.Lock()
	d := m.demand
	m.mu.Unlock()
	if d == nil {
		return func() {}, nil
	}
	parent := ctx
	wait := m.loadTimeout
	if gatewayWait > 0 {
		wait = min(wait, max(gatewayWait-management.LoadDeadlineMarginSeconds*time.Second, time.Second))
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	fail := func() (func(), error) {
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		return nil, &loadError{management.ErrModelLoading}
	}
	for {
		l, gone := m.currentLoad(d)
		if gone != nil { // the previous engine is still shutting down
			select {
			case <-gone:
				continue
			case <-ctx.Done():
				return fail()
			}
		}
		select {
		case <-l.ready:
		case <-ctx.Done():
			return fail()
		}
		if l.err != nil {
			return nil, l.err
		}
		m.mu.Lock()
		ok := d.cur == l && !l.unloading
		if ok {
			d.active++
		}
		m.mu.Unlock()
		if ok {
			return func() { m.release(d, l, keepAlive) }, nil
		}
	}
}

// release ends a request's claim on the engine l and applies its keep-alive: an extension, or (negative) the unload
// when no other request runs.
func (m *ModelManager) release(d *demand, l *engineLoad, keepAlive time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.active--
	d.last = time.Now()
	switch {
	case keepAlive < 0 && d.active == 0 && d.cur == l && !l.unloading && !time.Now().Before(d.keepUntil):
		l.unloading = true
		close(l.stop)
	case keepAlive > 0:
		keepAlive = min(keepAlive, management.MaxKeepAliveSeconds*time.Second)
		d.keepUntil = laterOf(d.keepUntil, d.last.Add(keepAlive))
	}
}

// currentLoad returns the load to wait for, starting one in standby. gone is set instead when the current engine is
// being unloaded: wait for it, then ask again.
func (m *ModelManager) currentLoad(d *demand) (l *engineLoad, gone <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.cur != nil && d.cur.unloading {
		return nil, d.cur.gone
	}
	if d.cur == nil {
		ctx, cancel := context.WithCancel(d.ctx)
		d.cur = &engineLoad{cancel: cancel, ready: make(chan struct{}), stop: make(chan struct{}), gone: make(chan struct{})}
		go m.runLoad(ctx, d, d.cur)
	}
	return d.cur, nil
}

// runLoad runs the engine of one load until it is unloaded, given up or the plan ends, then reports standby.
func (m *ModelManager) runLoad(ctx context.Context, d *demand, l *engineLoad) {
	p := d.plan
	m.updateStarting(p) // also clears the error of a previous failed load before awaitHealthy looks at it
	engineDone := make(chan struct{})
	go func() {
		defer close(engineDone)
		m.startEngine(ctx, p, d.path)
	}()
	l.err = m.awaitHealthy(ctx, p.Generation, engineDone)
	m.mu.Lock()
	d.last = time.Now() // a fresh engine is not idle yet
	m.mu.Unlock()
	close(l.ready)
	if l.err == nil {
		select {
		case <-l.stop:
		case <-engineDone: // given up for good
		case <-ctx.Done():
		}
	}
	l.cancel()
	<-engineDone
	m.mu.Lock()
	code := ""
	if m.report.Generation == p.Generation {
		code = m.report.Error // why the engine ended, if it did not end by unloading
	}
	m.mu.Unlock()
	u := modelUpdate(p, management.StateStandby)
	u.Error = code
	m.update(p.Generation, u)
	m.mu.Lock()
	d.cur = nil
	m.mu.Unlock()
	close(l.gone)
}

// awaitHealthy waits until an engine instance answers its health check.
func (m *ModelManager) awaitHealthy(ctx context.Context, gen string, engineDone <-chan struct{}) error {
	t := time.NewTicker(m.healthTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return &loadError{management.ErrModelLoading}
		case <-engineDone:
			return &loadError{management.ErrModelLoading}
		case <-t.C:
		}
		if m.shortOfMemory(gen) {
			return &loadError{management.ErrInsufficientMemorySlot}
		}
		for _, u := range m.InstanceURLs() {
			if m.isHealthy(ctx, u) {
				return nil
			}
		}
	}
}

func (m *ModelManager) isHealthy(ctx context.Context, base *url.URL) bool {
	if m.healthy != nil {
		return m.healthy(ctx, base)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base.String()+"/health", nil)
	m.keys.authorize(req, base.Host)
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
