package pool

import (
	"context"
	"crypto/tls"
	"localaiserver/internal/config"
	"testing"
	"time"
)

// queueWaiter starts AcquireWait and returns once the waiter is queued (or finished).
func queueWaiter(t *testing.T, p *Pool, req Request) chan error {
	t.Helper()
	want := p.Snapshot()[0].Queued + 1
	done := make(chan error, 1)
	go func() {
		_, rel, err := p.AcquireWait(context.Background(), "m", req)
		if rel != nil {
			rel(false)
		}
		done <- err
	}()
	for i := 0; i < 2000; i++ {
		select {
		case err := <-done:
			done <- err
			return done
		default:
		}
		if p.Snapshot()[0].Queued >= want {
			return done
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("waiter neither queued nor finished")
	return nil
}

func TestPerKeyQueueLimit(t *testing.T) {
	p := newQ(t, 1, 8)
	p.SetQueueKeyLimit(2)
	_, hold, _ := p.AcquireWait(context.Background(), "m", Request{Key: "k"})
	defer hold(false)
	queueWaiter(t, p, Request{Key: "a", User: "u1"})
	queueWaiter(t, p, Request{Key: "a", User: "u2"})
	// Rotating users must not buy a key extra queue room.
	if err := <-queueWaiter(t, p, Request{Key: "a", User: "u3"}); err != ErrQueueFull {
		t.Fatalf("third waiter of key a: %v", err)
	}
	queueWaiter(t, p, Request{Key: "b"}) // other keys are unaffected
	// Legacy callers pass KeyID\x00UserID in Key and share the same limit.
	if err := <-queueWaiter(t, p, Request{Key: "a\x00u9"}); err != ErrQueueFull {
		t.Fatalf("legacy key form: %v", err)
	}
}

func TestDefaultKeyLimit(t *testing.T) {
	p := newQ(t, 1, 100)
	p.mu.Lock()
	defer p.mu.Unlock()
	if got := p.keyLimitLocked(); got != 25 {
		t.Fatalf("default per-key limit %d", got)
	}
	p.maxQueue = 6
	if got := p.keyLimitLocked(); got != 4 {
		t.Fatalf("default per-key limit %d", got)
	}
}

func TestRoundRobinKeysThenUsers(t *testing.T) {
	p := newQ(t, 1, 100)
	_, hold, _ := p.AcquireWait(context.Background(), "m", Request{Key: "k"})
	out := make(chan string, 8)
	for i, r := range []struct{ key, user, name string }{
		{"a", "u1", "a-u1"}, {"a", "u2", "a-u2"}, {"a", "u3", "a-u3"}, {"b", "x", "b-x"},
	} {
		enqueue(t, p, out, r.name, Request{Key: r.key, User: r.user}, i+1)
	}
	hold(false)
	var got []string
	for i := 0; i < 4; i++ {
		got = append(got, <-out)
	}
	// Key a does not get three turns before b: order is a, b, a, a.
	if got[0] != "a-u1" || got[1] != "b-x" || got[2] != "a-u2" || got[3] != "a-u3" {
		t.Fatalf("order %v", got)
	}
}

func TestLastReplicaGoneFailsWaiters(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	dyn(t, p, "x", 1, true)
	_, hold, err := p.AcquireWait(context.Background(), "d", Request{})
	if err != nil {
		t.Fatal(err)
	}
	defer hold(false)
	w := make(chan error, 1)
	go func() { _, _, err := p.AcquireWait(context.Background(), "d", Request{Key: "a"}); w <- err }()
	for p.Snapshot()[0].Queued != 1 {
		time.Sleep(time.Millisecond)
	}
	p.Heartbeat("x", false, time.Minute)
	select {
	case err := <-w:
		if err != ErrUnavailable {
			t.Fatalf("err=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter not failed when the last replica went away")
	}
}

func TestRevokedReplicaFailsWaitersOnRecheck(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	revoked := false
	if err := p.AddDynamic(config.Node{ID: "x", Model: "d", Revision: "r", Capacity: 1}, &tls.Config{MinVersion: tls.VersionTLS12}, func() bool { return !revoked }); err != nil {
		t.Fatal(err)
	}
	p.Heartbeat("x", true, time.Minute)
	_, hold, _ := p.AcquireWait(context.Background(), "d", Request{})
	defer hold(false)
	w := make(chan error, 1)
	go func() { _, _, err := p.AcquireWait(context.Background(), "d", Request{}); w <- err }()
	for p.Snapshot()[0].Queued != 1 {
		time.Sleep(time.Millisecond)
	}
	p.mu.Lock()
	revoked = true
	p.mu.Unlock()
	p.Recheck()
	if err := <-w; err != ErrUnavailable {
		t.Fatalf("err=%v", err)
	}
}

func TestStaticNodeHealthHalfOpen(t *testing.T) {
	p, _ := New([]config.Node{{ID: "s", Model: "m", Capacity: 2}})
	t.Cleanup(p.Close)
	fail := func() {
		n, rel := tryAcquire(p, "m")
		if n == nil {
			t.Fatal("node unexpectedly unusable")
		}
		rel(true)
		p.mu.Lock()
		p.nodes[0].failedUntil = time.Time{} // skip the 5 s back-off, keep the failure count
		p.mu.Unlock()
	}
	fail()
	fail()
	if st := p.Snapshot()[0]; st.State != "configured" || st.ConsecutiveFailures != 2 {
		t.Fatalf("%+v", st)
	}
	n, rel := tryAcquire(p, "m")
	if n == nil {
		t.Fatal("unusable")
	}
	rel(true) // third failure
	if st := p.Snapshot()[0]; st.State != "unavailable" {
		t.Fatalf("%+v", st)
	}
	if n, _ := tryAcquire(p, "m"); n != nil {
		t.Fatal("unavailable node was picked")
	}
	p.mu.Lock()
	if d := time.Until(p.nodes[0].failedUntil); d < 29*time.Second || d > 31*time.Second {
		t.Fatalf("cooldown %v", d)
	}
	p.nodes[0].failedUntil = time.Now().Add(-time.Millisecond) // cooldown over
	p.mu.Unlock()
	if st := p.Snapshot()[0]; st.State != "half-open" {
		t.Fatalf("%+v", st)
	}
	probe, relProbe := tryAcquire(p, "m")
	if probe == nil {
		t.Fatal("no probe allowed")
	}
	if n, _ := tryAcquire(p, "m"); n != nil {
		t.Fatal("second concurrent probe allowed")
	}
	relProbe(true) // failed probe: back to unavailable for another cooldown
	if st := p.Snapshot()[0]; st.State != "unavailable" {
		t.Fatalf("%+v", st)
	}
	p.mu.Lock()
	p.nodes[0].failedUntil = time.Time{}
	p.mu.Unlock()
	probe, relProbe = tryAcquire(p, "m")
	if probe == nil {
		t.Fatal("no probe allowed")
	}
	relProbe(false)
	if st := p.Snapshot()[0]; st.State != "configured" || st.ConsecutiveFailures != 0 {
		t.Fatalf("%+v", st)
	}
	if n, _ := tryAcquire(p, "m"); n == nil {
		t.Fatal("recovered node not usable")
	}
}
