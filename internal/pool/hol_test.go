package pool

import (
	"context"
	"localaiserver/internal/config"
	"testing"
	"time"
)

func newBigSmall(t *testing.T) *Pool {
	t.Helper()
	p, err := New([]config.Node{{ID: "big", Model: "m", Capacity: 1}, {ID: "small", Model: "m", Capacity: 1}})
	if err != nil {
		t.Fatal(err)
	}
	p.SetQueueLimits(100, time.Minute)
	p.SetCapacity("big", 1, 1000)
	p.SetCapacity("small", 1, 100)
	t.Cleanup(p.Close)
	return p
}

type grant struct {
	n   *Node
	rel func(Outcome)
}

func waitFor(t *testing.T, ch <-chan grant) grant {
	t.Helper()
	select {
	case g := <-ch:
		if g.n == nil {
			t.Fatal("acquire failed")
		}
		return g
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
		return grant{}
	}
}

func acquireAsync(p *Pool, req Request) <-chan grant {
	ch := make(chan grant, 1)
	go func() {
		n, rel, err := p.AcquireWait(context.Background(), "m", req)
		if err != nil {
			ch <- grant{}
			return
		}
		ch <- grant{n, rel}
	}()
	return ch
}

func acquireNow(t *testing.T, p *Pool, req Request) grant {
	t.Helper()
	n, rel, err := p.AcquireWait(context.Background(), "m", req)
	if err != nil {
		t.Fatal(err)
	}
	return grant{n, rel}
}

func TestSmallPassesWaitingBig(t *testing.T) {
	p := newBigSmall(t)
	big := acquireNow(t, p, Request{PromptTokens: 500})
	small := acquireNow(t, p, Request{PromptTokens: 10})
	if big.n.Config.ID != "big" || small.n.Config.ID != "small" {
		t.Fatal("unexpected placement")
	}
	bigW := acquireAsync(p, Request{Key: "a", PromptTokens: 500})
	waitQueued(t, p, 1)
	smallW := acquireAsync(p, Request{Key: "b", PromptTokens: 10})
	waitQueued(t, p, 2)
	small.rel(OutcomeOK) // frees the small node: the small waiter passes the queued big one
	if g := waitFor(t, smallW); g.n.Config.ID != "small" {
		t.Fatalf("small waiter got %s", g.n.Config.ID)
	}
	select {
	case <-bigW:
		t.Fatal("big waiter granted too early")
	default:
	}
	big.rel(OutcomeOK)
	if g := waitFor(t, bigW); g.n.Config.ID != "big" {
		t.Fatalf("big waiter got %s", g.n.Config.ID)
	}
}

func TestBigNotStarved(t *testing.T) {
	p := newBigSmall(t)
	big := acquireNow(t, p, Request{PromptTokens: 500})
	small := acquireNow(t, p, Request{PromptTokens: 10})
	bigW := acquireAsync(p, Request{Key: "big", PromptTokens: 500})
	waitQueued(t, p, 1)
	// A stream of small requests passes the big waiter until it becomes reserved.
	for i := 0; i < reserveAfterSkips+2; i++ {
		w := acquireAsync(p, Request{Key: "s", PromptTokens: 10})
		waitQueued(t, p, 2)
		small.rel(OutcomeOK)
		small = waitFor(t, w)
	}
	// A new small waiter must not take the big node once it frees: the reserved waiter does.
	w := acquireAsync(p, Request{Key: "s2", PromptTokens: 10})
	waitQueued(t, p, 2)
	big.rel(OutcomeOK)
	if g := waitFor(t, bigW); g.n.Config.ID != "big" {
		t.Fatalf("big waiter got %s", g.n.Config.ID)
	}
	select {
	case <-w:
		t.Fatal("small waiter should wait for the small node")
	default:
	}
	small.rel(OutcomeOK)
	if g := waitFor(t, w); g.n.Config.ID != "small" {
		t.Fatalf("small waiter got %s", g.n.Config.ID)
	}
}

func TestNewcomerNotDelayedByBlockedWaiter(t *testing.T) {
	p := newBigSmall(t)
	big := acquireNow(t, p, Request{PromptTokens: 500}) // takes the only big node
	bigW := acquireAsync(p, Request{Key: "a", PromptTokens: 500})
	waitQueued(t, p, 1) // an Interactive waiter is now queued ("blocked")
	smallW := acquireAsync(p, Request{Key: "b", PromptTokens: 10})
	select {
	case g := <-smallW:
		if g.n == nil || g.n.Config.ID != "small" {
			t.Fatal("small newcomer got wrong node")
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("small newcomer delayed although the small node is free")
	}
	select {
	case <-bigW:
		t.Fatal("big waiter granted too early")
	default:
	}
	big.rel(OutcomeOK)
	waitFor(t, bigW)
}

func TestSetCapacityFailsUnfittableWaiters(t *testing.T) {
	p := newBigSmall(t)
	big := acquireNow(t, p, Request{PromptTokens: 500})
	small := acquireNow(t, p, Request{PromptTokens: 10})
	errc := make(chan error, 1)
	go func() {
		_, _, err := p.AcquireWait(context.Background(), "m", Request{Key: "a", PromptTokens: 500})
		errc <- err
	}()
	waitQueued(t, p, 1)
	p.SetCapacity("big", 1, 200) // no node can hold 500 tokens any more
	select {
	case err := <-errc:
		if err != ErrContextTooLarge {
			t.Fatalf("err = %v, want ErrContextTooLarge", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter not failed immediately")
	}
	p.mu.Lock()
	left := p.queuedLocked("m")
	p.mu.Unlock()
	if left != 0 {
		t.Fatal("queue not empty")
	}
	big.rel(OutcomeOK)
	small.rel(OutcomeOK)
}
