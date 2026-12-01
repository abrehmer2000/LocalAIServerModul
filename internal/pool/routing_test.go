package pool

import (
	"context"
	"errors"
	"fmt"
	"localaiserver/internal/config"
	"testing"
	"time"
)

func routePool(t *testing.T, caps ...int) *Pool {
	t.Helper()
	var cs []config.Node
	for i, c := range caps {
		cs = append(cs, config.Node{ID: fmt.Sprint("n", i), Model: "m", Capacity: c})
	}
	p, err := New(cs)
	if err != nil {
		t.Fatal(err)
	}
	p.SetQueueLimits(10, time.Second)
	t.Cleanup(p.Close)
	return p
}

func acq(t *testing.T, p *Pool, req Request) (*Node, func(Outcome)) {
	t.Helper()
	n, rel, err := p.AcquireWait(context.Background(), "m", req)
	if err != nil {
		t.Fatal(err)
	}
	return n, rel
}

func TestContextFitExcludesSmallNode(t *testing.T) {
	p := routePool(t, 1, 1)
	p.SetCapacity("n0", 0, 1000)
	p.SetCapacity("n1", 0, 8000)
	for i := 0; i < 3; i++ {
		n, rel := acq(t, p, Request{PromptTokens: 5000})
		if n.Config.ID != "n1" {
			t.Fatalf("got %s", n.Config.ID)
		}
		rel(OutcomeOK)
	}
}

func TestContextTooLarge(t *testing.T) {
	p := routePool(t, 1, 1)
	p.SetCapacity("n0", 0, 1000)
	p.SetCapacity("n1", 0, 2000)
	if _, _, err := p.AcquireWait(context.Background(), "m", Request{PromptTokens: 3000}); !errors.Is(err, ErrContextTooLarge) {
		t.Fatalf("err=%v", err)
	}
	// Unknown context counts as fitting.
	p2 := routePool(t, 1)
	_, rel := acq(t, p2, Request{PromptTokens: 1 << 20})
	rel(OutcomeOK)
}

func TestAffinitySticksAndFallsBack(t *testing.T) {
	p := routePool(t, 1, 1)
	first, rel := acq(t, p, Request{Affinity: "conv"})
	rel(OutcomeOK)
	for i := 0; i < 4; i++ {
		n, rel := acq(t, p, Request{Affinity: "conv"})
		if n != first {
			t.Fatalf("iteration %d moved from %s to %s", i, first.Config.ID, n.Config.ID)
		}
		rel(OutcomeOK)
	}
	// Occupy the affinity node: the request falls back to the other node without waiting.
	hold, holdRel := acq(t, p, Request{Affinity: "conv"})
	if hold != first {
		t.Fatal("expected affinity node")
	}
	other, otherRel := acq(t, p, Request{Affinity: "conv"})
	if other == first {
		t.Fatal("busy affinity node reused")
	}
	otherRel(OutcomeOK)
	holdRel(OutcomeOK)
}

func TestFasterNodePreferred(t *testing.T) {
	p := routePool(t, 1, 1)
	for i := 0; i < 5; i++ {
		p.Observe("n0", 100, 10*time.Second) // 10 tok/s
		p.Observe("n1", 100, time.Second)    // 100 tok/s
	}
	p.Observe("n0", 4, time.Second) // ignored: too few tokens
	p.Observe("n1", 100, 0)         // ignored: no elapsed
	for i := 0; i < 3; i++ {
		n, rel := acq(t, p, Request{})
		if n.Config.ID != "n1" {
			t.Fatalf("got %s", n.Config.ID)
		}
		rel(OutcomeOK)
	}
	st := p.Snapshot()
	if st[0].TokensPerSecond != 10 || st[1].TokensPerSecond != 100 {
		t.Fatalf("tps %+v", st)
	}
	// With n1 busy the slower node is still used.
	_, hold := acq(t, p, Request{})
	n, rel := acq(t, p, Request{})
	if n.Config.ID != "n0" {
		t.Fatalf("got %s", n.Config.ID)
	}
	rel(OutcomeOK)
	hold(OutcomeOK)
}

func TestObserveEWMA(t *testing.T) {
	p := routePool(t, 1)
	p.Observe("n0", 100, time.Second)
	p.Observe("n0", 200, time.Second)
	if got := p.Snapshot()[0].TokensPerSecond; got < 119.9 || got > 120.1 {
		t.Fatalf("ewma %v", got)
	}
}

func TestAffinityLRUBounded(t *testing.T) {
	a := newAffinityLRU(3)
	for i := 0; i < 10; i++ {
		a.put(fmt.Sprint(i), "n")
	}
	if a.ll.Len() != 3 || len(a.m) != 3 {
		t.Fatalf("len %d/%d", a.ll.Len(), len(a.m))
	}
	if _, ok := a.get("0"); ok {
		t.Fatal("oldest not evicted")
	}
	if _, ok := a.get("9"); !ok {
		t.Fatal("newest missing")
	}
}
