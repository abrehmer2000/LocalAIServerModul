package agent

import (
	"context"
	"net/http"
	"testing"
	"time"

	"localaiserver/internal/management"
)

func TestUnloadRespectsKeepUntil(t *testing.T) {
	f := newDemandFixture(t, 3600)
	f.waitState(t, management.StateStandby)
	r := &Runner{Manager: f.m}
	rel, err := f.m.EnsureLoaded(context.Background(), time.Hour, 0) // client A asks to keep the model for an hour
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if _, err = r.loadOnly(context.Background(), -time.Second, 0); err != nil { // client B asks to unload
		t.Fatal(err)
	}
	rel, err = f.m.EnsureLoaded(context.Background(), -time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	rel()
	f.waitState(t, management.StateRunning) // the report can lag behind under load; only a later drop counts
	time.Sleep(150 * time.Millisecond)
	if f.state() != management.StateRunning {
		t.Fatal("an unload request cut short another client's keep-alive")
	}
	f.m.mu.Lock()
	f.m.demand.keepUntil = time.Now().Add(-time.Second)
	f.m.mu.Unlock()
	if _, err = r.loadOnly(context.Background(), -time.Second, 0); err != nil {
		t.Fatal(err)
	}
	f.waitState(t, management.StateStandby)
}

func TestEnsureLoadedEndsBeforeGatewayDeadline(t *testing.T) {
	f := newDemandFixture(t, 3600)
	f.waitState(t, management.StateStandby)
	f.healthy.Store(false)
	f.m.loadTimeout = time.Minute
	start := time.Now()
	// The gateway waits 31 s more: the 30 s margin leaves the agent one second to load.
	_, err := f.m.EnsureLoaded(context.Background(), 0, 31*time.Second)
	if loadErrorCode(err) != management.ErrModelLoading {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("waited %v, want about 1s", d)
	}
}

func TestLoadOnlyAnswerTellsTheUnloadResult(t *testing.T) {
	f := newDemandFixture(t, 3600)
	f.waitState(t, management.StateStandby)
	r := &Runner{Manager: f.m}
	answer := func(keepAlive time.Duration) string {
		t.Helper()
		b, err := r.loadOnly(context.Background(), keepAlive, 0)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if a := answer(-time.Second); a != `{"unloaded":false}` { // nothing loaded
		t.Fatalf("standby: %s", a)
	}
	if a := answer(time.Hour); a != "{}" { // a load keeps the old answer
		t.Fatalf("load: %s", a)
	}
	if a := answer(-time.Second); a != `{"unloaded":false,"reason":"keep_alive"}` {
		t.Fatalf("kept: %s", a)
	}
	f.m.mu.Lock()
	f.m.demand.keepUntil = time.Now().Add(-time.Second)
	f.m.mu.Unlock()
	if a := answer(-time.Second); a != `{"unloaded":true}` {
		t.Fatalf("unload: %s", a)
	}
}

func TestDeadlineSecondsHeader(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 0, "x": 0, "-5": 0, "0": 0, "90": 90 * time.Second} {
		h := http.Header{}
		h.Set(management.LoadDeadlineHeader, v)
		if got := deadlineSeconds(h); got != want {
			t.Errorf("%q = %v, want %v", v, got, want)
		}
	}
}
