package gateway

import (
	"strconv"
	"sync"
	"time"

	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

// An unload by keep_alive 0 forces the next request into a cold start for everyone using the model. A key may
// therefore ask for it only once per unloadInterval and model; admin keys are not limited.
const unloadInterval = 30 * time.Second

type unloadLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time // key id + model -> last accepted unload request
}

// allow records and accepts an unload request unless the same key asked for the same model less than unloadInterval ago.
func (l *unloadLimiter) allow(keyID, model string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last = map[string]time.Time{}
	}
	if len(l.last) > 1024 { // forget expired entries so the map stays small
		for k, t := range l.last {
			if now.Sub(t) >= unloadInterval {
				delete(l.last, k)
			}
		}
	}
	k := keyID + "\x00" + model
	if t, ok := l.last[k]; ok && now.Sub(t) < unloadInterval {
		return false
	}
	l.last[k] = now
	return true
}

// auditUnload records an unload request: outcome "forwarded" (sent to the node named in e) or "rate_limited".
func (g *Gateway) auditUnload(e event.Event, outcome string) {
	e.Type, e.Outcome, e.Status = "model.unload_requested", outcome, 200
	_ = g.append(e) // a failed write latches the audit failure itself
}

// unloadRequested tells whether the gateway passes an unload request on to the agent.
func unloadRequested(keepAliveHeader string) bool {
	return keepAliveHeader == strconv.Itoa(management.KeepAliveUnload)
}
