package gateway

import (
	"encoding/json"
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

// auditUnload records an unload request: outcome "forwarded", "unloaded", "ignored_keep_alive" or "not_loaded"
// (sent to the node named in e, see unloadOutcome), "rate_limited" or "in_use_by_others".
func (g *Gateway) auditUnload(e event.Event, outcome string) {
	e.Type, e.Outcome, e.Status = "model.unload_requested", outcome, 200
	_ = g.append(e) // a failed write latches the audit failure itself
}

// unloadRequested tells whether the gateway passes an unload request on to the agent.
func unloadRequested(keepAliveHeader string) bool {
	return keepAliveHeader == strconv.Itoa(management.KeepAliveUnload)
}

// A team member must not cold-start the model for colleagues who just used it (and send no keep_alive): a non-admin
// unload only takes effect when no other key owner used the model within the last unloadGrace. Two minutes
// outlast a typical pause between two turns of someone's conversation.
const unloadGrace = 120 * time.Second

// ownerOf is the key owner an unload or usage belongs to.
func ownerOf(e event.Event) string {
	if e.UserID != "" {
		return e.UserID
	}
	return e.KeyID
}

type usageKey struct{ model, owner string }

// modelUsage remembers when each key owner last sent a request for a model.
type modelUsage struct {
	mu   sync.Mutex
	last map[usageKey]time.Time
}

func (u *modelUsage) note(model, owner string, now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last == nil {
		u.last = map[usageKey]time.Time{}
	}
	if len(u.last) > 1024 { // forget expired entries so the map stays small
		for k, t := range u.last {
			if now.Sub(t) >= unloadGrace {
				delete(u.last, k)
			}
		}
	}
	u.last[usageKey{model, owner}] = now
}

// usedByOthers tells whether an owner other than the given one used the model less than unloadGrace ago.
func (u *modelUsage) usedByOthers(model, owner string, now time.Time) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	for k, t := range u.last {
		if k.model == model && k.owner != owner && now.Sub(t) < unloadGrace {
			return true
		}
	}
	return false
}

// unloadOutcome maps an agent's load-path answer to an audit outcome. Older agents answer {} (outcome "forwarded").
func unloadOutcome(answer []byte) string {
	var v struct {
		Unloaded *bool  `json:"unloaded"`
		Reason   string `json:"reason"`
	}
	_ = json.Unmarshal(answer, &v)
	switch {
	case v.Unloaded == nil:
		return "forwarded"
	case *v.Unloaded:
		return "unloaded"
	case v.Reason == "keep_alive":
		return "ignored_keep_alive"
	}
	return "not_loaded"
}
