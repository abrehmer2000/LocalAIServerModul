package pool

import (
	"context"
	"crypto/tls"
	"sync/atomic"
	"testing"
	"time"

	"localaiserver/internal/config"
)

func newStatic(t *testing.T) *Pool {
	p, _ := New([]config.Node{{ID: "s", Model: "m", Capacity: 2}})
	t.Cleanup(p.Close)
	return p
}

func TestNeutralDoesNotHealHalfOpen(t *testing.T) {
	p := newStatic(t)
	for i := 0; i < unhealthyAfter; i++ {
		n, rel := tryAcquire(p, "m")
		if n == nil {
			t.Fatal("unusable")
		}
		rel(OutcomeFailure)
	}
	if st := p.Snapshot()[0]; st.State != "unavailable" {
		t.Fatalf("3 failures: %+v", st)
	}
	p.mu.Lock()
	p.nodes[0].failedUntil = time.Now().Add(-time.Millisecond)
	p.mu.Unlock()
	probe, rel := tryAcquire(p, "m")
	if probe == nil {
		t.Fatal("no probe")
	}
	rel(OutcomeNeutral)
	st := p.Snapshot()[0]
	if st.State != "half-open" || st.ConsecutiveFailures != unhealthyAfter {
		t.Fatalf("neutral healed or counted: %+v", st)
	}
	n, rel2 := tryAcquire(p, "m")
	if n == nil {
		t.Fatal("probe slot not returned")
	}
	rel2(OutcomeNeutral)
}

func TestFewerThanThreeFailuresNoBackoff(t *testing.T) {
	p := newStatic(t)
	for i := 0; i < unhealthyAfter-1; i++ {
		_, rel := tryAcquire(p, "m")
		rel(OutcomeFailure)
	}
	if n, _ := tryAcquire(p, "m"); n == nil {
		t.Fatal("backed off before threshold")
	}
}

func TestDynamicBackoffAfterThreeFailures(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	if err := p.AddDynamic(config.Node{
		ID:       "d",
		Model:    "m",
		Revision: "r",
		Capacity: 1,
	}, &tls.Config{MinVersion: tls.VersionTLS12}, func() Auth { return AuthYes }); err != nil {
		t.Fatal(err)
	}
	p.Heartbeat("d", true, time.Hour)
	for i := 0; i < unhealthyAfter; i++ {
		n, rel := tryAcquire(p, "m")
		if n == nil {
			t.Fatalf("backed off after %d failures", i)
		}
		rel(OutcomeFailure)
	}
	if n, _ := tryAcquire(p, "m"); n != nil {
		t.Fatal("dynamic node usable after 3 failures")
	}
}

func TestUnknownAuthorizationKeepsWaiters(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	var state atomic.Int32
	state.Store(int32(AuthUnknown))
	if err := p.AddDynamic(config.Node{
		ID:       "d",
		Model:    "m",
		Revision: "r",
		Capacity: 1,
	}, &tls.Config{MinVersion: tls.VersionTLS12}, func() Auth { return Auth(state.Load()) }); err != nil {
		t.Fatal(err)
	}
	p.Heartbeat("d", true, time.Hour)
	type res struct {
		rel func(Outcome)
		err error
	}
	out := make(chan res, 1)
	go func() {
		_, rel, err := p.AcquireWait(context.Background(), "m", Request{})
		out <- res{rel, err}
	}()
	for { // wait until queued
		p.mu.Lock()
		q := p.queues["m"]
		queued := q != nil && q.n == 1
		p.mu.Unlock()
		if queued {
			break
		}
		select {
		case r := <-out:
			t.Fatalf("unknown authorization resolved the waiter: %v", r.err)
		default:
		}
	}
	p.dispatch("d") // lookup still unknown: waiter stays queued
	select {
	case r := <-out:
		t.Fatalf("waiter finished on unknown authorization: %v", r.err)
	default:
	}
	state.Store(int32(AuthYes))
	p.dispatch("d")
	r := <-out
	if r.err != nil {
		t.Fatalf("err=%v", r.err)
	}
	r.rel(OutcomeOK)
}

func TestOldRequestReleaseDoesNotEndProbe(t *testing.T) {
	p := newStatic(t)
	_, old := tryAcquire(p, "m") // in flight before the node turned half-open
	p.mu.Lock()
	p.nodes[0].consecFails = unhealthyAfter
	p.mu.Unlock()
	probe, relProbe := tryAcquire(p, "m")
	if probe == nil {
		t.Fatal("no probe")
	}
	old(OutcomeNeutral)
	if n, rel := tryAcquire(p, "m"); n != nil {
		rel(OutcomeNeutral)
		t.Fatal("old request release opened the half-open node while the probe runs")
	}
	relProbe(OutcomeNeutral)
	n, rel := tryAcquire(p, "m")
	if n == nil {
		t.Fatal("probe release did not free the half-open slot")
	}
	rel(OutcomeNeutral)
}
