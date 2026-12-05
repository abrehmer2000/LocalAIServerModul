package pool

import (
	"context"
	"testing"
)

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
