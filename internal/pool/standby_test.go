package pool

import (
	"crypto/tls"
	"localaiserver/internal/config"
	"testing"
	"time"
)

func TestPickPrefersRunningEngineOverStandby(t *testing.T) {
	p, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	for _, id := range []string{"standby", "running"} {
		n := config.Node{ID: id, URL: "https://127.0.0.1:9999", Model: "m", Revision: "r", Capacity: 1}
		if err = p.AddDynamic(n, tc, func() Auth { return AuthYes }); err != nil {
			t.Fatal(err)
		}
		p.Heartbeat(id, true, time.Minute)
	}
	p.SetEngine("standby", Engine{Running: false})
	p.SetEngine("running", Engine{Running: true})
	for i := 0; i < 4; i++ { // the cursor rotates, the choice must not
		got, release := tryAcquire(p, "m")
		if got == nil || got.Config.ID != "running" {
			t.Fatalf("round %d: picked %v, want the running node", i, got)
		}
		release(OutcomeOK)
	}
	got, hold := tryAcquire(p, "m") // running node busy: standby is the last resort
	if got == nil || got.Config.ID != "running" {
		t.Fatal("setup failed")
	}
	if got, _ = tryAcquire(p, "m"); got == nil || got.Config.ID != "standby" {
		t.Fatalf("picked %v, want standby when the running node is busy", got)
	}
	hold(OutcomeOK)
}
