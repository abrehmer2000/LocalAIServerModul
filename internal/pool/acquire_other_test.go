package pool

import (
	"context"
	"testing"
	"time"

	"localaiserver/internal/config"
)

// The re-route takes a free slot of another node, but never jumps ahead of requests that wait in the fair queue.
func TestAcquireOtherRespectsQueue(t *testing.T) {
	p, err := New([]config.Node{{ID: "a", Model: "m", Capacity: 1}, {ID: "b", Model: "m", Capacity: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	p.SetQueueLimits(10, time.Minute)
	na, relA, err := p.AcquireWait(context.Background(), "m", Request{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	other, rel := p.AcquireOther("m", Request{Key: "k"}, na)
	if other == nil || other == na {
		t.Fatalf("free node of the model not chosen: %v", other)
	}
	rel(OutcomeNeutral)
	relA(OutcomeOK)
	p.mu.Lock() // a waiter that nobody has dispatched yet
	p.queues["m"].add(&waiter{ready: make(chan struct{}), req: Request{Key: "z", Class: Interactive}, since: time.Now()})
	p.mu.Unlock()
	if n, _ := p.AcquireOther("m", Request{Key: "k"}, na); n != nil {
		t.Fatal("re-route jumped the queue")
	}
}
