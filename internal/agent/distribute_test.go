package agent

import (
	"context"
	"localaiserver/internal/management"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/engine"
)

type fakeEngine struct {
	srv     *httptest.Server
	mu      sync.Mutex
	hits    int
	healthy bool
	header  string
	block   chan struct{}
}

func newFake(t *testing.T) *fakeEngine {
	f := &fakeEngine{healthy: true}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		ok, block := f.healthy, f.block
		f.mu.Unlock()
		switch r.URL.Path {
		case "/health":
			if !ok {
				http.Error(w, "down", http.StatusServiceUnavailable)
			}
		case "/v1/models":
			w.Write([]byte(`{"data":[{"id":"m"}]}`))
		default:
			f.mu.Lock()
			f.hits++
			f.header = r.Header.Get(affinityHeader)
			f.mu.Unlock()
			if block != nil {
				<-block
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEngine) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.hits }

func distRunner(t *testing.T, fs ...*fakeEngine) *Runner {
	var urls []*url.URL
	for _, f := range fs {
		u, _ := url.Parse(f.srv.URL)
		urls = append(urls, u)
	}
	return distRunner2(urls)
}

func distRunner2(urls []*url.URL) *Runner {
	identity := management.Identity{Node: config.Node{UpstreamModel: "m"}}
	return &Runner{
		state: State{Identity: identity}, upstream: urls[0], transport: &http.Transport{},
		instances: func() []*url.URL { return urls },
	}
}

func doPost(h http.Handler, key string) int {
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
	if key != "" {
		req.Header.Set(affinityHeader, key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestAffinitySticksAndHeaderStripped(t *testing.T) {
	a, b, c := newFake(t), newFake(t), newFake(t)
	r := distRunner(t, a, b, c)
	h := r.Handler()
	for i := 0; i < 6; i++ {
		doPost(h, "5e55a42")
	}
	hits := []int{a.count(), b.count(), c.count()}
	nonzero := 0
	for _, n := range hits {
		if n > 0 {
			nonzero++
			if n != 6 {
				t.Fatal(hits)
			}
		}
	}
	if nonzero != 1 {
		t.Fatal("affinity not sticky", hits)
	}
	for _, f := range []*fakeEngine{a, b, c} {
		if f.header != "" {
			t.Fatal("affinity header forwarded")
		}
	}
	// Different keys spread over instances.
	seen := map[string]bool{}
	for i := 0; i < 40; i++ {
		seen[r.pick(string(rune('a'+i%26))+strings.Repeat("k", i)).Host] = true
	}
	if len(seen) < 2 {
		t.Fatal("no spread", seen)
	}
}

func TestLeastActiveAndFailedInstanceSkipped(t *testing.T) {
	a, b := newFake(t), newFake(t)
	a.block = make(chan struct{})
	r := distRunner(t, a, b)
	h := r.Handler()
	done := make(chan struct{})
	go func() { doPost(h, ""); close(done) }() // first request goes to a (tie -> first) and blocks
	deadline := time.Now().Add(5 * time.Second)
	for a.count() == 0 { // wait until the blocking request has reached instance a
		if time.Now().After(deadline) {
			t.Fatal("first request never reached instance a")
		}
		time.Sleep(time.Millisecond)
	}
	doPost(h, "")
	if b.count() != 1 {
		t.Fatal("least-active did not pick idle instance")
	}
	close(a.block)
	<-done

	b.mu.Lock()
	b.healthy = false
	b.mu.Unlock()
	if !r.Ready(context.Background()) {
		t.Fatal("node must be ready with one healthy instance")
	}
	before := a.count()
	for i := 0; i < 4; i++ {
		doPost(h, "")
		doPost(h, "a11e")
	}
	if b.count() != 1 || a.count() != before+8 {
		t.Fatal("failed instance not skipped", a.count(), b.count())
	}
	a.mu.Lock()
	a.healthy = false
	a.mu.Unlock()
	if r.Ready(context.Background()) {
		t.Fatal("no healthy instance must not be ready")
	}
}

func TestReportAggregation(t *testing.T) {
	m := &ModelManager{}
	m.report.Generation, m.report.State, m.report.GPU = "g", "running", "x"
	run := &engineRun{props: make([]instanceProps, 2), alive: 2}
	m.hw.Backend = engine.BackendCUDA
	run.props[0] = instanceProps{ok: true, slots: 4, per: 32768, version: "b1"}
	run.props[1] = instanceProps{ok: true, slots: 3, per: 16384, version: "b1"}
	m.aggregate(run, "g", "auto")
	m.syncInstances(run, "g")
	r := m.report
	if r.Slots != 7 || r.CtxPerSlot != 16384 || r.Instances != 2 || r.EngineVersion != "b1" {
		t.Fatalf("%+v", r)
	}
	run.alive, run.props[1] = 1, instanceProps{}
	m.aggregate(run, "g", "auto")
	m.syncInstances(run, "g")
	if m.report.Slots != 4 || m.report.CtxPerSlot != 32768 || m.report.Instances != 1 {
		t.Fatalf("%+v", m.report)
	}
}

func TestInstanceURLs(t *testing.T) {
	m := &ModelManager{engine: "http://127.0.0.1:8082"}
	if u := m.InstanceURLs(); len(u) != 1 || u[0].Host != "127.0.0.1:8082" {
		t.Fatal(u)
	}
	m.run = &engineRun{profiles: make([]engine.Profile, 3)}
	if u := m.InstanceURLs(); len(u) != 3 || u[2].Host != "127.0.0.1:8084" {
		t.Fatal(u)
	}
}

func TestAffinityFallsBackWhenSaturated(t *testing.T) {
	a, b := newFake(t), newFake(t)
	r := distRunner(t, a, b)
	r.slotsFn = func() []int { return []int{2, 2} }
	urls := r.upstreams()
	hashed := r.pick("k")
	hi := 0
	if hashed.Host == urls[1].Host {
		hi = 1
	}
	r.instState(urls[hi]).active.Store(1)
	if r.pick("k").Host != hashed.Host {
		t.Fatal("free slot: affinity must hold")
	}
	r.instState(urls[hi]).active.Store(2)
	if got := r.pick("k"); got.Host == hashed.Host {
		t.Fatal("saturated instance still chosen")
	}
}
