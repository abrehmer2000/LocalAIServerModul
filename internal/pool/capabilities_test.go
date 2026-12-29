package pool

import (
	"context"
	"testing"
	"time"
)

func TestCapabilitiesSumNodesOfOneModel(t *testing.T) {
	p := visionPair(t)
	_, release, err := p.AcquireWait(context.Background(), "d", Request{NeedVision: true})
	if err != nil {
		t.Fatal(err)
	}
	c := p.Capabilities("d")
	if c.State != "ready" || !c.Vision || c.SlotsTotal != 2 || c.SlotsActive != 1 || c.SlotsFree != 1 {
		t.Fatalf("one slot in use: %+v", c)
	}
	release(OutcomeOK)
	if c = p.Capabilities("d"); c.SlotsFree != 2 || c.SlotsActive != 0 {
		t.Fatalf("after release: %+v", c)
	}
}

// During a restart the model is unavailable but still known to take images.
func TestCapabilitiesKeepVisionWhileNotReady(t *testing.T) {
	p := visionPair(t)
	p.Heartbeat("plain", false, time.Minute)
	p.Heartbeat("seeing", false, time.Minute)
	if c := p.Capabilities("d"); c.State != "unavailable" || !c.Vision || c.SlotsFree != 0 || c.SlotsTotal != 2 {
		t.Fatalf("restarting: %+v", c)
	}
	if c := p.Capabilities("nope"); c.SlotsTotal != 0 || c.Vision || c.State != "unavailable" {
		t.Fatalf("unknown model: %+v", c)
	}
}
