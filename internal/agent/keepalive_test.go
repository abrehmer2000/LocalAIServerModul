package agent

import (
	"context"
	"net/http"
	"testing"
	"time"

	"localaiserver/internal/management"
)

func TestOnDemandKeepAliveExtendsUnload(t *testing.T) {
	f := newDemandFixture(t, 0)
	f.waitState(t, management.StateStandby)
	f.m.mu.Lock()
	f.m.demand.ttl = 100 * time.Millisecond
	f.m.mu.Unlock()
	release, err := f.m.EnsureLoaded(context.Background(), 700*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if at := f.m.Report().UnloadAt; at == 0 {
		t.Error("a loaded on-demand engine must report its unload time")
	}
	time.Sleep(450 * time.Millisecond) // well past the idle time, inside the keep-alive
	if f.state() != management.StateRunning {
		t.Fatal("unloaded before keep_alive ended")
	}
	// A shorter keep_alive never shortens what is already granted.
	release, err = f.m.EnsureLoaded(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	release()
	time.Sleep(100 * time.Millisecond)
	if f.state() != management.StateRunning {
		t.Fatal("a shorter keep_alive shortened the granted time")
	}
	f.waitState(t, management.StateStandby)
	if at := f.m.Report().UnloadAt; at != 0 {
		t.Errorf("standby reports unload time %d", at)
	}
}

func TestKeepAliveSecondsHeader(t *testing.T) {
	for v, want := range map[string]int{"": 0, "x": 0, "-3": 0, "0": 0, "90": 90, "99999": management.MaxKeepAliveSeconds} {
		h := http.Header{}
		h.Set(management.KeepAliveHeader, v)
		if got := keepAliveSeconds(h); got != want {
			t.Errorf("%q = %d, want %d", v, got, want)
		}
	}
}
