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
	release, err := f.m.EnsureLoaded(context.Background(), 700*time.Millisecond, 0)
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
	release, err = f.m.EnsureLoaded(context.Background(), 10*time.Millisecond, 0)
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
	maxKA := management.MaxKeepAliveSeconds
	for v, want := range map[string]int{"": 0, "x": 0, "-3": 0, "-1": management.KeepAliveUnload, "0": 0, "90": 90, "99999": maxKA} {
		h := http.Header{}
		h.Set(management.KeepAliveHeader, v)
		if got := keepAliveSeconds(h); got != want {
			t.Errorf("%q = %d, want %d", v, got, want)
		}
	}
}

func TestOnDemandUnloadAfterRelease(t *testing.T) {
	f := newDemandFixture(t, 3600)
	f.waitState(t, management.StateStandby)
	r1, err := f.m.EnsureLoaded(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	r1()
	other, err := f.m.EnsureLoaded(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	last, err := f.m.EnsureLoaded(context.Background(), -time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	last()
	time.Sleep(100 * time.Millisecond)
	if f.state() != management.StateRunning {
		t.Fatal("unloaded while another request was still running")
	}
	other() // no unload request of its own, but the last one asked: it stays up
	time.Sleep(100 * time.Millisecond)
	if f.state() != management.StateRunning {
		t.Fatal("a request without keep_alive 0 unloaded the model")
	}
	again, err := f.m.EnsureLoaded(context.Background(), -time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	again()
	f.waitState(t, management.StateStandby)
	if at := f.m.Report().UnloadAt; at != 0 {
		t.Errorf("standby reports unload time %d", at)
	}
}

func TestLoadOnlyUnloadsWithoutLoading(t *testing.T) {
	f := newDemandFixture(t, 3600)
	f.waitState(t, management.StateStandby)
	r := &Runner{Manager: f.m}
	if _, err := r.loadOnly(context.Background(), -time.Second, 0); err != nil || f.state() != management.StateStandby {
		t.Fatalf("unload in standby: %v, state %s", err, f.state())
	}
	if _, err := r.loadOnly(context.Background(), 0, 0); err != nil || f.state() != management.StateRunning {
		t.Fatalf("load: %v, state %s", err, f.state())
	}
	if _, err := r.loadOnly(context.Background(), -time.Second, 0); err != nil || f.state() != management.StateStandby {
		t.Fatalf("unload: %v, state %s", err, f.state())
	}
}
