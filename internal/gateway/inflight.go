package gateway

import (
	"context"
	"net/http"
	"sync"
	"time"

	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

// inflight counts running inference handlers so shutdown can wait for their terminal
// audit writes before the audit store is closed.
type inflight struct {
	mu      sync.Mutex
	n       int
	waiters []chan struct{}
}

func (f *inflight) enter() {
	f.mu.Lock()
	f.n++
	f.mu.Unlock()
}

func (f *inflight) leave() {
	f.mu.Lock()
	f.n--
	if f.n == 0 {
		for _, w := range f.waiters {
			close(w)
		}
		f.waiters = nil
	}
	f.mu.Unlock()
}

// track wraps an inference handler so Wait covers it, including its deferred audit writes.
func (g *Gateway) track(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		g.inflight.enter()
		defer g.inflight.leave()
		defer func() { g.met.endpoints.Delete(w.Header().Get("X-Request-ID")) }()
		r.Header.Del(management.KeepAliveHeader) // only the Ollama translation may set it, from the validated keep_alive
		r.Header.Del(management.LoadDeadlineHeader)
		h(w, r)
	}
}

// Wait blocks until every tracked handler has returned or ctx ends.
func (g *Gateway) Wait(ctx context.Context) error {
	f := &g.inflight
	f.mu.Lock()
	if f.n == 0 {
		f.mu.Unlock()
		return nil
	}
	w := make(chan struct{})
	f.waiters = append(f.waiters, w)
	f.mu.Unlock()
	select {
	case <-w:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop runs the whole shutdown sequence: refuse new inference work (503 shutting_down), keep
// the listener open for up to drain so running requests, and outbound agents delivering their
// results, can finish, then close the server (short grace), wait up to grace for handlers to
// write their terminal audit events and record gateway.stopped. The caller closes the audit
// store afterwards. forced reports that the drain window expired or handlers did not finish.
func (g *Gateway) Stop(server *http.Server, drain, grace time.Duration) (forced bool, err error) {
	g.BeginShutdown()
	dctx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	if werr := g.Wait(dctx); werr != nil {
		forced, err = true, werr
	}
	sctx, scancel := context.WithTimeout(context.Background(), grace)
	defer scancel()
	if serr := server.Shutdown(sctx); serr != nil {
		forced = true
		if err == nil {
			err = serr
		}
		_ = server.Close()
	}
	gctx, gcancel := context.WithTimeout(context.Background(), grace)
	defer gcancel()
	if werr := g.Wait(gctx); werr != nil {
		forced = true
		err = werr
	}
	outcome := "drained"
	if forced {
		outcome = "forced"
	}
	actx, acancel := context.WithTimeout(context.Background(), auditAppendTimeout)
	defer acancel()
	if aerr := g.audit.Append(actx, event.Event{Type: "gateway.stopped", Outcome: outcome}); aerr != nil && err == nil {
		err = aerr
	}
	return forced, err
}
