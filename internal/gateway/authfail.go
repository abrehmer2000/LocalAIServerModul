package gateway

import (
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"localaiserver/internal/event"
)

const (
	authFailLimit    = 20          // failed attempts per source IP and window before 429
	authFailWindow   = time.Minute // rate-limit window and interval of the summary audit event
	authFailMaxIPs   = 4096        // tracked source IPs; further ones share one extra bucket
	authSummaryIPs   = 10          // source IPs named in one summary event
	authOverflowAddr = "*"
)

// authFailures keeps unauthenticated requests off the audit database: a flood of wrong keys must not fill the
// append-only chain or block real requests behind synchronous writes. Failures are counted per source IP
// (RemoteAddr only; X-Forwarded-For is attacker-controlled) and written as one auth.rejected_summary per window.
type authFailures struct {
	mu      sync.Mutex
	window  time.Duration
	ips     map[string]*ipFailures
	pending int                 // rejections not yet in an audit summary
	seen    map[string]struct{} // up to authSummaryIPs source IPs of the pending rejections
	timer   *time.Timer
}

type ipFailures struct {
	count int
	reset time.Time
}

// note counts one failed attempt from ip and arms the summary timer (flush) if none runs. When the limit is
// exceeded it returns how long the client must wait.
func (a *authFailures) note(ip string, now time.Time, flush func()) (retry time.Duration, limited bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.window == 0 {
		a.window = authFailWindow
	}
	if a.ips == nil {
		a.ips, a.seen = map[string]*ipFailures{}, map[string]struct{}{}
	}
	f := a.ips[ip]
	if f == nil && len(a.ips) >= authFailMaxIPs {
		for k, v := range a.ips {
			if !now.Before(v.reset) {
				delete(a.ips, k)
			}
		}
		if len(a.ips) >= authFailMaxIPs {
			ip = authOverflowAddr
			f = a.ips[ip]
		}
	}
	if f == nil {
		f = &ipFailures{reset: now.Add(a.window)}
		a.ips[ip] = f
	} else if !now.Before(f.reset) {
		f.count, f.reset = 0, now.Add(a.window)
	}
	f.count++
	a.pending++
	if len(a.seen) < authSummaryIPs {
		a.seen[ip] = struct{}{}
	}
	if a.timer == nil {
		a.timer = time.AfterFunc(a.window, flush)
	}
	if f.count > authFailLimit {
		return max(f.reset.Sub(now), time.Second), true
	}
	return 0, false
}

// take returns the pending summary event, if any, and starts the next window.
func (a *authFailures) take() (event.Event, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.timer = nil
	if a.pending == 0 {
		return event.Event{}, false
	}
	ips := make([]string, 0, len(a.seen))
	for ip := range a.seen {
		ips = append(ips, ip)
	}
	slices.Sort(ips)
	e := event.Event{Type: "auth.rejected_summary", Status: 401, Outcome: "invalid_api_key", Count: a.pending,
		SourceIPs: strings.Join(ips, ",")}
	a.pending, a.seen = 0, map[string]struct{}{}
	return e, true
}

func (a *authFailures) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
}

func sourceIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// flushAuthSummary writes the pending rejection count; a real write failure latches like any other append.
func (g *Gateway) flushAuthSummary() {
	if e, ok := g.authFail.take(); ok {
		if err := g.append(e); err != nil {
			slog.Error("audit write failed", "event", e.Type, "err", err)
		}
	}
}

// rejectUnauthenticated answers a request without a valid key. It never touches the database: the attempt is
// counted for the summary event and the metrics, and an IP over the limit gets 429.
func (g *Gateway) rejectUnauthenticated(w http.ResponseWriter, r *http.Request, e event.Event) {
	retry, limited := g.authFail.note(sourceIP(r), g.now(), g.flushAuthSummary)
	e.Type, e.Status, e.Outcome = "request.rejected", 401, "invalid_api_key"
	if limited {
		e.Status, e.Outcome = 429, "too_many_auth_failures"
	}
	g.recordTerminal(e)
	if limited {
		w.Header().Set("Retry-After", strconv.Itoa(int((retry+time.Second-1)/time.Second)))
		apiError(w, 429, e.Outcome, "Zu viele fehlgeschlagene Anmeldungen von dieser Adresse; bitte später erneut versuchen")
		return
	}
	apiError(w, 401, e.Outcome, "Gültiger API-Schlüssel als Bearer-Token erforderlich (Header Authorization: Bearer <Schlüssel>)")
}
