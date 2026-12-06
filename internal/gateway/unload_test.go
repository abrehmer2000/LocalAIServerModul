package gateway

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
	"localaiserver/internal/pool"
)

const (
	adminUnloadKey = "admin-unload-key-never-used-in-production"
	otherKey       = "other-team-key-never-used-in-production"
)

// unloadFixture serves model "chat" from one outbound agent whose transport records the requests it gets.
type unloadFixture struct {
	url   string
	g     *Gateway
	audit *memoryAudit
	paths atomic.Int32 // requests that reached the agent
	now   atomic.Int64 // fake clock in seconds
	// loadAnswer is the agent's answer on the load path; empty = {} like an older agent.
	loadAnswer atomic.Value
}

func newUnloadFixture(t *testing.T) *unloadFixture {
	t.Helper()
	f := &unloadFixture{audit: &memoryAudit{}}
	filler := node("filler", "http://127.0.0.1:1")
	filler.Model = "other"
	c := cfg(filler)
	h := sha256.Sum256([]byte(adminUnloadKey))
	c.Keys = append(c.Keys, config.Key{ID: "adm-01", SHA256: hex.EncodeToString(h[:]), Admin: true})
	h2 := sha256.Sum256([]byte(otherKey))
	c.Keys = append(c.Keys, config.Key{ID: "app-02", SHA256: hex.EncodeToString(h2[:])})
	g, err := New(c, f.audit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	f.g = g
	g.now = func() time.Time { return time.Unix(f.now.Load(), 0) }
	n := node("a1", "https://a1.invalid")
	n.Connection = "outbound"
	if err = g.pool.AddDynamic(n, &tls.Config{MinVersion: tls.VersionTLS12}, func() pool.Auth { return pool.AuthYes }); err != nil {
		t.Fatal(err)
	}
	g.pool.Heartbeat("a1", true, time.Minute)
	g.pool.SetEngine("a1", pool.Engine{Running: true})
	g.pool.SetTransport("a1", rtFunc(func(r *http.Request) (*http.Response, error) {
		f.paths.Add(1)
		if r.URL.Path == management.LoadPath {
			a, _ := f.loadAnswer.Load().(string)
			return reply(200, cmp.Or(a, "{}"))(r)
		}
		return reply(200, `{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`)(r)
	}))
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	f.url = s.URL
	return f
}

func (f *unloadFixture) unload(t *testing.T, key, body string) string {
	t.Helper()
	req, _ := http.NewRequest("POST", f.url+"/api/generate", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(b.String(), `"done_reason":"unload"`) {
		t.Fatalf("%d %s", resp.StatusCode, b.String())
	}
	return b.String()
}

func (f *unloadFixture) events(typ string) []event.Event {
	f.audit.mu.Lock()
	defer f.audit.mu.Unlock()
	var out []event.Event
	for _, e := range f.audit.events {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func TestUnloadIsRateLimitedPerKeyAndModel(t *testing.T) {
	f := newUnloadFixture(t)
	const body = `{"model":"chat","keep_alive":0}`
	f.unload(t, testKey, body)
	if f.paths.Load() != 1 {
		t.Fatalf("first unload did not reach the agent: %d", f.paths.Load())
	}
	f.now.Add(10)
	f.unload(t, testKey, body) // answered in Ollama style, but ignored
	if f.paths.Load() != 1 {
		t.Fatalf("second unload within 30 s reached the agent: %d", f.paths.Load())
	}
	f.now.Add(25)
	f.unload(t, testKey, body)
	if f.paths.Load() != 2 {
		t.Fatalf("unload after the interval was ignored: %d", f.paths.Load())
	}
	ev := f.events("model.unload_requested")
	var got []string
	for _, e := range ev {
		got = append(got, e.Outcome+"/"+e.KeyID+"/"+e.UserID+"/"+e.Model+"/"+e.NodeID)
	}
	want := []string{"forwarded/app-01/app-01/chat/a1", "rate_limited/app-01/app-01/chat/", "forwarded/app-01/app-01/chat/a1"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("audit events %v, want %v", got, want)
	}
}

func TestRateLimitedUnloadOfRealRequestStillAnswers(t *testing.T) {
	f := newUnloadFixture(t)
	f.unload(t, testKey, `{"model":"chat","keep_alive":0}`)
	code, out := post(t, f.url, "/api/generate", `{"model":"chat","prompt":"hi","stream":false,"keep_alive":0}`)
	if code != 200 || !strings.Contains(out, `"response":"hi"`) {
		t.Fatalf("%d %s", code, out)
	}
	if n := len(f.events("model.unload_requested")); n != 2 {
		t.Fatalf("%d unload events, want forwarded and rate_limited", n)
	}
}

func TestAdminUnloadIsNotLimited(t *testing.T) {
	f := newUnloadFixture(t)
	for range 3 {
		f.unload(t, adminUnloadKey, `{"model":"chat","keep_alive":0}`)
	}
	if f.paths.Load() != 3 {
		t.Fatalf("admin unloads reaching the agent: %d, want 3", f.paths.Load())
	}
}

func TestUnloadLimiterForgetsOldKeys(t *testing.T) {
	var l unloadLimiter
	now := time.Unix(1000, 0)
	for i := range 1100 {
		l.allow("k"+strconv.Itoa(i), "m", now)
	}
	if !l.allow("x", "m", now.Add(time.Minute)) || len(l.last) > 2 {
		t.Fatalf("expired entries kept: %d", len(l.last))
	}
}

// The gateway tells the agent how long it still waits and drops a header a client sent itself.
func TestLoadDeadlineHeaderToAgentAndStrippedFromClients(t *testing.T) {
	var mu sync.Mutex
	var seen string
	url, _ := agentGateway(t, map[string]http.RoundTripper{"a1": rtFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = r.Header.Get(management.LoadDeadlineHeader)
		mu.Unlock()
		return reply(200, `{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`)(r)
	})}, []string{"a1"})
	req, _ := http.NewRequest("POST", url+"/v1/chat/completions", strings.NewReader(chatBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set(management.LoadDeadlineHeader, "99999") // a client must not set it
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	n, err := strconv.Atoi(seen)
	if err != nil || n < 55 || n > 60 { // cfg() uses a 60 s timeout
		t.Fatalf("deadline header %q, want the gateway's remaining timeout", seen)
	}
}

func TestRerouteIsAudited(t *testing.T) {
	ok := reply(200, `{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`)
	url, g := agentGateway(t, map[string]http.RoundTripper{"a1": reply(503, `{"error":"model_loading"}`), "a2": ok},
		[]string{"a1", "a2"})
	if status, body := post(t, url, "/v1/chat/completions", chatBody); status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	a := g.audit.(*memoryAudit)
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.events {
		if e.Type == "inference.rerouted" {
			if e.NodeID != "a2" || e.Outcome != "model_loading from a1" || e.KeyID != "app-01" {
				t.Fatalf("reroute event %+v", e)
			}
			return
		}
	}
	t.Fatal("no inference.rerouted event")
}

func (f *unloadFixture) use(t *testing.T, key string) {
	t.Helper()
	req, _ := http.NewRequest("POST", f.url+"/api/generate", strings.NewReader(`{"model":"chat","prompt":"hi","stream":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("use: %d", resp.StatusCode)
	}
}

func (f *unloadFixture) outcomes() string {
	var got []string
	for _, e := range f.events("model.unload_requested") {
		got = append(got, e.Outcome)
	}
	return strings.Join(got, " ")
}

func TestUnloadWaitsWhileOthersUseTheModel(t *testing.T) {
	f := newUnloadFixture(t)
	const body = `{"model":"chat","keep_alive":0}`
	f.use(t, otherKey)
	paths := f.paths.Load()
	f.now.Add(60)
	f.unload(t, testKey, body) // a colleague used the model a minute ago: answered, not forwarded
	if f.paths.Load() != paths {
		t.Fatal("unload reached the agent although another key used the model")
	}
	f.use(t, testKey) // own use does not count against oneself
	f.now.Add(61)     // the colleague's last use is now 121 s ago
	f.unload(t, testKey, body)
	if f.paths.Load() != paths+2 { // the own request and the unload
		t.Fatalf("unload after the grace time did not reach the agent: %d", f.paths.Load())
	}
	if got := f.outcomes(); got != "in_use_by_others forwarded" {
		t.Fatalf("outcomes %q", got)
	}
}

func TestAdminAndSoleUserUnloadAtOnce(t *testing.T) {
	f := newUnloadFixture(t)
	const body = `{"model":"chat","keep_alive":0}`
	f.use(t, testKey)
	f.use(t, otherKey)
	f.unload(t, adminUnloadKey, body)
	f.unload(t, adminUnloadKey, body)
	if got := f.outcomes(); got != "forwarded forwarded" {
		t.Fatalf("admin outcomes %q", got)
	}
	g := newUnloadFixture(t)
	g.use(t, testKey)
	g.unload(t, testKey, body)
	if got := g.outcomes(); got != "forwarded" {
		t.Fatalf("sole user outcomes %q", got)
	}
}

func TestInUseUnloadDoesNotConsumeRateLimit(t *testing.T) {
	f := newUnloadFixture(t)
	const body = `{"model":"chat","keep_alive":0}`
	f.use(t, otherKey)
	f.unload(t, testKey, body)
	f.now.Add(121)
	f.unload(t, testKey, body)
	if got := f.outcomes(); got != "in_use_by_others forwarded" {
		t.Fatalf("outcomes %q", got)
	}
}

func TestUnloadOutcomeFollowsAgentAnswer(t *testing.T) {
	for answer, want := range map[string]string{
		`{}`: "forwarded", `{"unloaded":true}`: "unloaded", `{"unloaded":false,"reason":"keep_alive"}`: "ignored_keep_alive",
		`{"unloaded":false}`: "not_loaded", `nonsense`: "forwarded",
	} {
		f := newUnloadFixture(t)
		f.loadAnswer.Store(answer)
		f.unload(t, testKey, `{"model":"chat","keep_alive":0}`)
		if got := f.outcomes(); got != want {
			t.Errorf("answer %s: outcome %q, want %q", answer, got, want)
		}
	}
}

func TestModelUsageForgetsOldEntries(t *testing.T) {
	var u modelUsage
	now := time.Unix(1000, 0)
	for i := range 1100 {
		u.note("m", "o"+strconv.Itoa(i), now)
	}
	u.note("m", "x", now.Add(unloadGrace))
	if len(u.last) > 2 || u.usedByOthers("m", "x", now.Add(unloadGrace)) {
		t.Fatalf("expired entries kept: %d", len(u.last))
	}
}

// A remaining time below one second must not be sent as 0, which the agent reads as "unknown".
func TestLoadDeadlineSecondsIsAtLeastOne(t *testing.T) {
	if n := loadDeadlineSeconds(time.Now().Add(400 * time.Millisecond)); n != 1 {
		t.Fatalf("%d", n)
	}
	if n := loadDeadlineSeconds(time.Now().Add(-time.Second)); n != 1 {
		t.Fatalf("%d", n)
	}
	if n := loadDeadlineSeconds(time.Now().Add(30*time.Second + 500*time.Millisecond)); n != 30 {
		t.Fatalf("%d", n)
	}
}

// The Ollama answer of an unload names the result in the extra field ki_unload, so `ki-basis stop` can report it.
func TestUnloadAnswerCarriesResult(t *testing.T) {
	const body = `{"model":"chat","keep_alive":0}`
	f := newUnloadFixture(t)
	f.loadAnswer.Store(`{"unloaded":true}`)
	if got := f.unload(t, testKey, body); !strings.Contains(got, `"ki_unload":"unloaded"`) {
		t.Fatalf("unloaded: %s", got)
	}
	if got := f.unload(t, testKey, body); !strings.Contains(got, `"ki_unload":"rate_limited"`) {
		t.Fatalf("rate limit: %s", got)
	}
	f = newUnloadFixture(t)
	f.loadAnswer.Store(`{"unloaded":false,"reason":"keep_alive"}`)
	if got := f.unload(t, testKey, body); !strings.Contains(got, `"ki_unload":"ignored_keep_alive"`) {
		t.Fatalf("keep_alive: %s", got)
	}
	f = newUnloadFixture(t)
	f.use(t, otherKey)
	if got := f.unload(t, testKey, body); !strings.Contains(got, `"ki_unload":"in_use_by_others"`) {
		t.Fatalf("in use: %s", got)
	}
	f = newUnloadFixture(t) // an older agent answers {}: no result to report
	if got := f.unload(t, testKey, body); strings.Contains(got, "ki_unload") {
		t.Fatalf("older agent: %s", got)
	}
}
