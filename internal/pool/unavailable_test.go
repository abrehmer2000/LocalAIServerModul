package pool

import (
	"context"
	"crypto/tls"
	"localaiserver/internal/config"
	"testing"
	"time"
)

func dyn(t *testing.T, p *Pool, id string, capacity int, ready bool) {
	t.Helper()
	if err := p.AddDynamic(config.Node{
		ID:       id,
		Model:    "d",
		Revision: "r",
		Capacity: capacity,
	}, &tls.Config{MinVersion: tls.VersionTLS12}, func() Auth { return authOf(true) }); err != nil {
		t.Fatal(err)
	}
	if ready {
		p.Heartbeat(id, true, time.Minute)
	}
}

func TestUnavailableModelFailsImmediately(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	dyn(t, p, "x", 1, false) // registered but never heartbeated
	start := time.Now()
	_, _, err := p.AcquireWait(context.Background(), "d", Request{})
	if err != ErrUnavailable || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
	if _, _, err = p.AcquireWait(context.Background(), "nope", Request{}); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestBusyIsNotUnavailable(t *testing.T) {
	p := newQ(t, 1, 10)
	_, hold, _ := p.AcquireWait(context.Background(), "m", Request{})
	defer hold(OutcomeOK)
	out := make(chan string, 1)
	enqueue(t, p, out, "w", Request{Key: "a"}, 1) // queues instead of ErrUnavailable
}

func TestSetCapacityClampedToGrant(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	dyn(t, p, "x", 2, true)
	if o, n, ok := p.SetCapacity("x", 8, 0); !ok || o != 2 || n != 2 {
		t.Fatalf("%d %d %v", o, n, ok)
	}
	if o, n, ok := p.SetCapacity("x", 1, 0); !ok || o != 2 || n != 1 {
		t.Fatalf("%d %d %v", o, n, ok)
	}
	if _, _, ok := p.SetCapacity("missing", 1, 0); ok {
		t.Fatal("missing node reported ok")
	}
}
