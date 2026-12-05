package pool

import (
	"context"
	"testing"
	"time"

	"localaiserver/internal/config"
)

// visionPair has a free text-only node "plain" and a vision node "seeing" (capacity 1 each, model "d").
func visionPair(t *testing.T) *Pool {
	t.Helper()
	p, _ := New(nil)
	t.Cleanup(p.Close)
	dyn(t, p, "plain", 1, true)
	dyn(t, p, "seeing", 1, true)
	p.SetVision("seeing", true)
	return p
}

func acquireD(p *Pool, req Request) <-chan error {
	ch := make(chan error, 1)
	go func() {
		_, _, err := p.AcquireWait(context.Background(), "d", req)
		ch <- err
	}()
	return ch
}

func waitQueuedD(t *testing.T, p *Pool, n int) {
	t.Helper()
	eventually(t, "queued waiters", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.queuedLocked("d") == n
	})
}

func TestStarvedImageWaiterKeepsTextNodeFree(t *testing.T) {
	p := visionPair(t)
	_, rel, err := p.AcquireWait(context.Background(), "d", Request{NeedVision: true}) // occupies "seeing"
	if err != nil {
		t.Fatal(err)
	}
	defer rel(OutcomeOK)
	img := acquireD(p, Request{Key: "img", NeedVision: true})
	waitQueuedD(t, p, 1)
	p.mu.Lock()
	for _, w := range p.queues["d"].scanLocked() {
		w.skips = reserveAfterSkips + 1 // starved: reserved from now on
	}
	p.mu.Unlock()
	// The reserved image waiter can only use "seeing"; a text request must still get "plain".
	ctx, cancel := context.WithTimeout(context.Background(), time.Second) // must be served at once, not after a timeout
	defer cancel()
	n, textRel, err := p.AcquireWait(ctx, "d", Request{Key: "txt"})
	if err != nil || n.Config.ID != "plain" {
		t.Fatalf("text request: node %v err %v", n, err)
	}
	textRel(OutcomeOK)
	select {
	case err := <-img:
		t.Fatalf("image waiter finished early: %v", err)
	default:
	}
}

func TestVisionNodeGoneFailsImageWaiterRetryable(t *testing.T) {
	p := visionPair(t)
	_, rel, err := p.AcquireWait(context.Background(), "d", Request{NeedVision: true})
	if err != nil {
		t.Fatal(err)
	}
	defer rel(OutcomeOK)
	img := acquireD(p, Request{NeedVision: true})
	waitQueuedD(t, p, 1)
	p.Heartbeat("seeing", true, -time.Second) // lease expired: "plain" remains, but cannot see
	p.dispatch("d")
	select {
	case err := <-img:
		if err != ErrUnavailable { // the seeing node may come back: retry, not a final no-vision
			t.Fatalf("err=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("image waiter not failed")
	}
}

func TestVisionAndContextNeedOneNode(t *testing.T) {
	p, err := New([]config.Node{{ID: "big", Model: "m", Capacity: 1}, {ID: "eyes", Model: "m", Capacity: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	p.SetCapacity("big", 1, 1000)
	p.SetCapacity("eyes", 1, 100)
	p.SetVision("eyes", true)
	// 500 tokens fit "big", images need "eyes": no single node does both.
	_, _, err = p.AcquireWait(context.Background(), "m", Request{PromptTokens: 500, NeedVision: true})
	if err != ErrContextTooLarge {
		t.Fatalf("err=%v", err)
	}
	n, rel, err := p.AcquireWait(context.Background(), "m", Request{PromptTokens: 50, NeedVision: true})
	if err != nil || n.Config.ID != "eyes" {
		t.Fatalf("node %v err %v", n, err)
	}
	rel(OutcomeOK)
}

func TestNeedVisionSkipsNodesWithoutVision(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	dyn(t, p, "plain", 4, true)
	dyn(t, p, "seeing", 4, true)
	// Without a vision node an image request is refused, never routed to "plain".
	if _, _, err := p.AcquireWait(context.Background(), "d", Request{NeedVision: true}); err != ErrNoVision {
		t.Fatalf("err=%v", err)
	}
	p.SetVision("seeing", true)
	for i := 0; i < 8; i++ {
		n, rel, err := p.AcquireWait(context.Background(), "d", Request{NeedVision: true})
		if err != nil || n.Config.ID != "seeing" {
			t.Fatalf("round %d: node %v err %v", i, n, err)
		}
		rel(OutcomeOK)
	}
	// Text requests still use both nodes.
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		n, rel, err := p.AcquireWait(context.Background(), "d", Request{})
		if err != nil {
			t.Fatal(err)
		}
		seen[n.Config.ID] = true
		rel(OutcomeOK)
	}
	if !seen["plain"] {
		t.Errorf("text requests never reached the node without vision: %v", seen)
	}
}

func TestVisionNodeNotReadyIsUnavailableNotNoVision(t *testing.T) {
	p, _ := New(nil)
	t.Cleanup(p.Close)
	dyn(t, p, "seeing", 1, true)
	p.SetVision("seeing", true)
	p.Heartbeat("seeing", false, time.Minute) // restarting
	if p.HasVision("d") || !p.KnowsVision("d") {
		t.Fatal("capability must be remembered while the node is not ready")
	}
	if _, _, err := p.AcquireWait(context.Background(), "d", Request{NeedVision: true}); err != ErrUnavailable {
		t.Fatalf("err=%v", err)
	}
	p.SetVision("seeing", false)
	p.Heartbeat("seeing", true, time.Minute)
	if _, _, err := p.AcquireWait(context.Background(), "d", Request{NeedVision: true}); err != ErrNoVision {
		t.Fatalf("err=%v", err)
	}
}
