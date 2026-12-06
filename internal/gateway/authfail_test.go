package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"localaiserver/internal/event"
)

func unauth(g *Gateway, remote string, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.RemoteAddr = remote
	// A spoofed forwarding header must neither change the bucket nor the summary.
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	g.Handler().ServeHTTP(w, req)
	return w
}

func newTestGateway(t *testing.T, a Auditor) *Gateway {
	t.Helper()
	g, err := New(cfg(node("n", "http://127.0.0.1:1")), a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g
}

func TestUnauthenticatedFloodWritesOneSummary(t *testing.T) {
	a := &memoryAudit{}
	g := newTestGateway(t, a)
	for i := 0; i < 1000; i++ {
		unauth(g, fmt.Sprintf("192.0.2.%d:5000", i%100), "") // 10 attempts each: below the limit
	}
	if len(a.events) != 0 {
		t.Fatalf("%d audit rows before the summary", len(a.events))
	}
	g.flushAuthSummary()
	if len(a.events) != 1 {
		t.Fatalf("want one summary row, got %d", len(a.events))
	}
	e := a.events[0]
	if e.Type != "auth.rejected_summary" || e.Count != 1000 || len(strings.Split(e.SourceIPs, ",")) != authSummaryIPs {
		t.Fatalf("bad summary %+v", e)
	}
	if strings.Contains(e.SourceIPs, "203.0.113.99") {
		t.Fatal("X-Forwarded-For was trusted")
	}
	g.flushAuthSummary()
	if len(a.events) != 1 {
		t.Fatal("empty window wrote a row")
	}
}

func TestAuthFailureRateLimit(t *testing.T) {
	a := &memoryAudit{}
	g := newTestGateway(t, a)
	for i := 0; i < authFailLimit; i++ {
		if w := unauth(g, "192.0.2.1:1", "wrong"); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	w := unauth(g, "192.0.2.1:2", "wrong")
	secs, _ := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != 429 || secs < 1 || secs > 60 || !strings.Contains(w.Body.String(), "too_many_auth_failures") {
		t.Fatalf("got %d retry=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	if w := unauth(g, "192.0.2.2:1", "wrong"); w.Code != 401 {
		t.Fatalf("other IP limited: %d", w.Code)
	}
	if w := unauth(g, "192.0.2.1:3", testKey); w.Code != 200 {
		t.Fatalf("valid key from limited IP: %d", w.Code)
	}
	if len(a.events) != 1 || a.events[0].Type != "models.listed" {
		t.Fatalf("limiter touched the audit: %+v", a.events)
	}
	g.now = func() time.Time { return time.Now().Add(2 * authFailWindow) }
	if w := unauth(g, "192.0.2.1:4", "wrong"); w.Code != 401 {
		t.Fatalf("window did not reset: %d", w.Code)
	}
}

func TestAuthFailureTableIsBounded(t *testing.T) {
	var f authFailures
	now := time.Now()
	for i := 0; i < authFailMaxIPs+500; i++ {
		f.note(fmt.Sprintf("ip-%d", i), now, func() {})
	}
	f.stop()
	if len(f.ips) > authFailMaxIPs+1 { // plus the shared overflow bucket
		t.Fatalf("%d tracked IPs", len(f.ips))
	}
	f.note("fresh", now.Add(2*authFailWindow), func() {}) // expired entries are purged to make room
	f.stop()
	if f.ips["fresh"] == nil {
		t.Fatal("new IP not tracked after purge")
	}
}

func TestAuthSummaryIsWrittenByTimer(t *testing.T) {
	a := &memoryAudit{}
	g := newTestGateway(t, a)
	g.authFail.window = 20 * time.Millisecond
	unauth(g, "192.0.2.1:1", "wrong")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		n := len(a.events)
		a.mu.Unlock()
		if n == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("summary not written")
}

// flakyAudit fails with err while err is set.
type flakyAudit struct {
	mu  sync.Mutex
	err error
}

func (a *flakyAudit) Append(context.Context, event.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

func (a *flakyAudit) set(err error) { a.mu.Lock(); a.err = err; a.mu.Unlock() }

func TestAppendTimeoutDoesNotLatch(t *testing.T) {
	a := &flakyAudit{err: fmt.Errorf("%w: %w", event.ErrTransient, context.DeadlineExceeded)}
	g := newTestGateway(t, a)
	if w := unauth(g, "192.0.2.1:1", testKey); w.Code != 503 {
		t.Fatalf("timed-out append must fail the request: %d", w.Code)
	}
	a.set(nil)
	if w := unauth(g, "192.0.2.1:1", testKey); w.Code != 200 {
		t.Fatalf("gateway stayed unavailable after a timeout: %d", w.Code)
	}
	a.set(errors.New("disk full"))
	if w := unauth(g, "192.0.2.1:1", testKey); w.Code != 503 {
		t.Fatalf("real error: %d", w.Code)
	}
	a.set(nil)
	if w := unauth(g, "192.0.2.1:1", testKey); w.Code != 503 {
		t.Fatalf("real write error must latch: %d", w.Code)
	}
}
