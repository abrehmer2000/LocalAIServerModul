package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

// demandFixture serves an on-demand plan with a shell script as engine; healthy decides when the engine "answers".
type demandFixture struct {
	m       *ModelManager
	ledger  *MemoryLedger
	starts  func() int
	healthy atomic.Bool
	stop    func()
}

func newDemandFixture(t *testing.T, idle int) *demandFixture {
	t.Helper()
	return newDemandFixtureOn(t, idle, &MemoryLedger{}, 0)
}

// newDemandFixtureOn is newDemandFixture for slot k of a shared ledger; opts come last and so win.
func newDemandFixtureOn(t *testing.T, idle int, ledger *MemoryLedger, k int, opts ...Option) *demandFixture {
	t.Helper()
	bin, starts := scriptEngine(t, "exec sleep 30")
	dir := t.TempDir()
	body := []byte("fixture model")
	sum := sha256.Sum256(body)
	model := filepath.Join(dir, "m.gguf")
	if err := os.WriteFile(model, body, 0600); err != nil {
		t.Fatal(err)
	}
	f := &demandFixture{ledger: ledger, starts: starts}
	f.m = NewModelManager(dir, bin, freeEngineURL(t), catalog.DefaultAlias, 0, append([]Option{WithLedger(ledger, k),
		withDetect(func() Hardware { return Hardware{RAMBytes: 64 << 30, PhysicalCores: 8, Backend: engine.BackendCPU} }),
		withPolicy(func(p *policy) { *p = fastPolicy() })}, opts...)...)
	f.m.ExistingModel = model
	f.m.modelCheck = func(string) error { return nil }
	f.m.idleTick, f.m.healthTick = 20*time.Millisecond, 10*time.Millisecond
	f.m.healthy = func(context.Context, *url.URL) bool { return f.healthy.Load() }
	f.healthy.Store(true)
	f.m.report.Generation = "g"
	spec := management.Model{
		ID: catalog.DefaultAlias, Repository: catalog.Default().Repository, Filename: catalog.Default().Filename,
		Commit: strings.Repeat("a", 40), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	plan := management.Plan{Generation: "g", Action: "start", Model: spec, GPU: "cpu", OnDemand: true, IdleSeconds: idle}
	go func() {
		f.m.execute(ctx, plan)
		close(done)
	}()
	f.stop = func() { cancel(); <-done; f.m.Close() }
	t.Cleanup(f.stop)
	return f
}

func (f *demandFixture) state() string { return f.m.Report().State }

func (f *demandFixture) waitState(t *testing.T, want string) {
	t.Helper()
	waitFor(t, func() bool { return f.state() == want })
}

func TestOnDemandLoadsOnFirstRequestAndReturnsToStandby(t *testing.T) {
	f := newDemandFixture(t, 0)
	f.waitState(t, management.StateStandby)
	f.m.mu.Lock()
	f.m.demand.ttl = 150 * time.Millisecond // below the one second a plan can express
	f.m.mu.Unlock()
	if f.starts() != 0 || f.ledger.Others(1) != (MemClaim{}) {
		t.Fatal("standby must hold no engine and no memory")
	}
	if !f.m.Loadable() {
		t.Fatal("a standby node must stay routable")
	}
	release, err := f.m.EnsureLoaded(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return f.starts() == 1 }) // the health seam may answer before the script has run
	if f.state() != management.StateRunning || f.ledger.Others(1) == (MemClaim{}) {
		t.Fatalf("not loaded: starts=%d state=%s", f.starts(), f.state())
	}
	time.Sleep(400 * time.Millisecond) // longer than the idle time, but a request is still running
	if f.state() != management.StateRunning {
		t.Fatal("unloaded while a request was running")
	}
	release()
	f.waitState(t, management.StateStandby)
	if held := f.ledger.Others(1); held != (MemClaim{}) {
		t.Fatalf("standby still holds %+v", held)
	}
	release2, err := f.m.EnsureLoaded(context.Background(), 0, 0)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	waitFor(t, func() bool { return f.starts() == 2 })
	release2()
}

func TestOnDemandConcurrentRequestsShareOneLoad(t *testing.T) {
	f := newDemandFixture(t, 0)
	f.waitState(t, management.StateStandby)
	f.healthy.Store(false)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := f.m.EnsureLoaded(context.Background(), 0, 0)
			if err != nil {
				t.Error(err)
				return
			}
			release()
		}()
	}
	time.Sleep(100 * time.Millisecond)
	f.healthy.Store(true)
	wg.Wait()
	waitFor(t, func() bool { return f.starts() >= 1 })
	if f.starts() != 1 {
		t.Fatalf("%d engine starts for one load", f.starts())
	}
}

func TestOnDemandCancelledRequestDoesNotAbortTheLoad(t *testing.T) {
	f := newDemandFixture(t, 0)
	f.waitState(t, management.StateStandby)
	f.healthy.Store(false)
	first, cancelFirst := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := f.m.EnsureLoaded(first, 0, 0)
		firstDone <- err
	}()
	waitFor(t, func() bool { return f.starts() == 1 })
	secondDone := make(chan error, 1)
	go func() {
		release, err := f.m.EnsureLoaded(context.Background(), 0, 0)
		if err == nil {
			release()
		}
		secondDone <- err
	}()
	cancelFirst()
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
	f.healthy.Store(true)
	if err := <-secondDone; err != nil {
		t.Fatalf("second request: %v", err)
	}
	if f.starts() != 1 {
		t.Fatalf("the load was restarted: %d starts", f.starts())
	}
}

func TestOnDemandLoadTimeoutAnswers503WithRetryAfter(t *testing.T) {
	f := newDemandFixture(t, 0)
	f.waitState(t, management.StateStandby)
	f.healthy.Store(false)
	f.m.loadTimeout = 100 * time.Millisecond
	_, err := f.m.EnsureLoaded(context.Background(), 0, 0)
	if loadErrorCode(err) != management.ErrModelLoading {
		t.Fatalf("err = %v", err)
	}
	r := &Runner{Manager: f.m}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
	r.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "10" ||
		!strings.Contains(rec.Body.String(), management.ErrModelLoading) {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	// The load goes on in the background: a patient request still gets its engine.
	f.healthy.Store(true)
	f.m.loadTimeout = 10 * time.Second
	release, err := f.m.EnsureLoaded(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestOnDemandWithoutMemoryAnswersInsufficientMemory(t *testing.T) {
	f := newDemandFixture(t, 0)
	f.waitState(t, management.StateStandby)
	f.ledger.Plan(5, MemClaim{RAM: 64 << 30}) // another slot holds the whole machine
	_, err := f.m.EnsureLoaded(context.Background(), 0, 0)
	if loadErrorCode(err) != management.ErrInsufficientMemorySlot {
		t.Fatalf("err = %v", err)
	}
	f.waitState(t, management.StateStandby) // a refused load ends in standby, not in an error that stops routing
}

func TestOnDemandReadyInStandby(t *testing.T) {
	f := newDemandFixture(t, 0)
	f.waitState(t, management.StateStandby)
	r := &Runner{Manager: f.m, upstream: &url.URL{Scheme: "http", Host: "127.0.0.1:1"}}
	if !r.Ready(context.Background()) {
		t.Fatal("standby must count as ready")
	}
}

// evictionSetup has slots 1 and 2 loaded (slot 1 used earlier) and returns a third slot that has room for only two.
func evictionSetup(t *testing.T) (host *SlotHost, a, b, c *demandFixture) {
	t.Helper()
	ledger := &MemoryLedger{}
	host = &SlotHost{slots: map[int]*Slot{}}
	a, b = newDemandFixtureOn(t, 0, ledger, 1), newDemandFixtureOn(t, 0, ledger, 2)
	for k, f := range map[int]*demandFixture{1: a, 2: b} {
		f.waitState(t, management.StateStandby)
		host.slots[k] = &Slot{Runner: &Runner{Manager: f.m}}
	}
	for _, f := range []*demandFixture{a, b} { // a is used first, so it is the least recently used
		release, err := f.m.EnsureLoaded(context.Background(), 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		release()
		time.Sleep(20 * time.Millisecond)
	}
	claim := ledger.Others(3)
	tight := func() Hardware {
		return Hardware{RAMBytes: claim.RAM + 5, PhysicalCores: 8, Backend: engine.BackendCPU}
	}
	c = newDemandFixtureOn(t, 0, ledger, 3, WithEvictor(host.evictFor(3)), withDetect(tight))
	c.waitState(t, management.StateStandby)
	return host, a, b, c
}

func TestOnDemandEvictsLeastRecentlyUsedSlot(t *testing.T) {
	_, a, b, c := evictionSetup(t)
	release, err := c.m.EnsureLoaded(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	a.waitState(t, management.StateStandby)
	c.waitState(t, management.StateRunning) // the report can lag behind a finished load, notably on slow macOS runners
	if b.state() != management.StateRunning {
		t.Fatalf("the recently used slot must stay loaded: b=%s", b.state())
	}
}

func TestOnDemandNeverEvictsActiveOrFixedSlots(t *testing.T) {
	host, a, b, c := evictionSetup(t)
	host.slots[0] = &Slot{Runner: &Runner{Manager: &ModelManager{}}} // a fixed slot: no on-demand plan
	for _, f := range []*demandFixture{a, b} {
		release, err := f.m.EnsureLoaded(context.Background(), 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	_, err := c.m.EnsureLoaded(context.Background(), 0, 0)
	if loadErrorCode(err) != management.ErrInsufficientMemorySlot {
		t.Fatalf("err = %v", err)
	}
	if a.state() != management.StateRunning || b.state() != management.StateRunning {
		t.Fatalf("an active slot was evicted: a=%s b=%s", a.state(), b.state())
	}
}
