package gateway

import (
	"context"
	"errors"
	"io"
	"localaiserver/internal/event"
	"localaiserver/internal/pool"
	"localaiserver/internal/tunnel"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	chatBody = `{"model":"chat","messages":[{"role":"user","content":"hi"}]}`
	msgBody  = `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`
)

func hasEvent(a *memoryAudit, f func(event.Event) bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.events {
		if f(e) {
			return true
		}
	}
	return false
}

func waitEvent(t *testing.T, a *memoryAudit, f func(event.Event) bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if hasEvent(a, f) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("audit event missing")
}

func TestUpstream400MapsToClientError(t *testing.T) {
	for _, c := range []struct {
		name, upstream, path, req, code, outcome string
		status                                   int
	}{
		{
			"context chat",
			"the request exceeds the available context size",
			"/v1/chat/completions",
			chatBody,
			"context_too_large",
			"upstream_context_too_large",
			400,
		},
		{"context 413", "Prompt is TOO LONG", "/v1/messages", msgBody, "context_too_large", "upstream_context_too_large", 413},
		{"other", "unknown sampler SECRET_UPSTREAM", "/v1/messages", msgBody, "invalid_request", "upstream_invalid_request", 400},
	} {
		t.Run(c.name, func(t *testing.T) {
			url, a := setup(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				io.WriteString(w, c.upstream)
			})
			for i := 0; i < 4; i++ { // a 4xx must never lock the node
				code, body := post(t, url, c.path, c.req)
				if code != 400 || strings.Contains(body, "SECRET_UPSTREAM") || strings.Contains(strings.ToLower(body), "sampler") {
					t.Fatalf("status %d body %s", code, body)
				}
				if c.path == "/v1/chat/completions" && !strings.Contains(body, c.code) {
					t.Fatalf("code missing: %s", body)
				}
				if c.code == "context_too_large" && c.path == "/v1/messages" && !strings.Contains(body, "too long") {
					t.Fatalf("message cannot trigger compaction: %s", body)
				}
			}
			waitEvent(t, a, func(e event.Event) bool {
				return e.Outcome == c.outcome && e.Status == 400 && e.Type == "inference.failed"
			})
		})
	}
}

func TestContextOverflowIsBounded(t *testing.T) {
	if !contextOverflow([]byte("x exceeds the available context y")) || contextOverflow([]byte("bad grammar")) {
		t.Fatal("substring match")
	}
}

func TestSingle5xxDoesNotLockNodeButStreakDoes(t *testing.T) {
	var fail atomic.Bool
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	})
	step := func(f bool, want int) {
		t.Helper()
		fail.Store(f)
		if code, body := post(t, url, "/v1/chat/completions", chatBody); code != want {
			t.Fatalf("fail=%v: status %d want %d: %s", f, code, want, body)
		}
	}
	for i := 0; i < 3; i++ { // 500, 500, success: the streak resets every time
		step(true, 502)
		step(true, 502)
		step(false, 200)
	}
	step(true, 502)
	step(true, 502)
	step(true, 502)  // third consecutive 5xx: served, then the node is penalized
	step(false, 429) // locked: the request waits out the queue and is refused as busy
}

func TestFaultOutcomes(t *testing.T) {
	want := map[faultKind]pool.Outcome{
		faultOK:        pool.OutcomeOK,
		faultNone:      pool.OutcomeNeutral,
		faultTransport: pool.OutcomeFailure,
		faultServer:    pool.OutcomeFailure,
	}
	for k, o := range want {
		if k.outcome() != o {
			t.Fatalf("fault %d -> %v, want %v", k, k.outcome(), o)
		}
	}
}

func TestAcquireFailureUnknownAndDeadline(t *testing.T) {
	if s, c, _, _ := acquireFailure(errors.New("boom")); s != 503 || c != "internal_error" {
		t.Fatalf("%d %s", s, c)
	}
	if s, _, _, _ := acquireFailure(context.DeadlineExceeded); s != 499 {
		t.Fatal(s)
	}
	if s, c, _, ra := acquireFailure(errShuttingDown); s != 503 || c != "shutting_down" || ra == "" {
		t.Fatalf("%d %s %s", s, c, ra)
	}
}

func TestStreamIdleTimeoutAbortsAndPenalizes(t *testing.T) {
	url, a, g := setupG(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done() // stall
	})
	g.idleTimeout = 150 * time.Millisecond
	start := time.Now()
	code, body := post(t, url, "/v1/chat/completions", strings.Replace(chatBody, `}]}`, `}],"stream":true}`, 1))
	if code != 200 || !strings.Contains(body, "stream_interrupted") || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s", code, body)
	}
	waitEvent(t, a, func(e event.Event) bool { return e.Type == "inference.failed" && e.Outcome == "upstream_idle_timeout" })
	for i := 1; i < 3; i++ { // each stalled stream is one failure; the pool locks the node after three
		post(t, url, "/v1/chat/completions", strings.Replace(chatBody, `}]}`, `}],"stream":true}`, 1))
	}
	if code, _ := post(t, url, "/v1/chat/completions", chatBody); code != 429 {
		t.Fatalf("three idle stalls must lock the node, got %d", code)
	}
}

func relay(t *testing.T, g *Gateway, d dialect, w http.ResponseWriter, upstream string) (faultKind, event.Event) {
	t.Helper()
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "text/event-stream")
	resp := rec.Result()
	resp.Body = io.NopCloser(strings.NewReader(upstream))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var e event.Event
	return g.relayStream(ctx, cancel, w, resp, "chat", &e, d), e
}

type dlWriter struct {
	*httptest.ResponseRecorder
	failWrite bool
}

func (d *dlWriter) SetWriteDeadline(time.Time) error { return nil }
func (d *dlWriter) Write(b []byte) (int, error) {
	if d.failWrite {
		return 0, errors.New("client gone")
	}
	return d.ResponseRecorder.Write(b)
}

func TestClientWriteErrorNeverPenalizes(t *testing.T) {
	g := &Gateway{idleTimeout: time.Minute}
	w := &dlWriter{ResponseRecorder: httptest.NewRecorder(), failWrite: true}
	f, e := relay(t, g, g.chatDialect(), w, "data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
	if f != faultNone || e.Outcome != "client_disconnected" {
		t.Fatalf("%v %s", f, e.Outcome)
	}
	// Truncated upstream is the node's fault, though.
	w = &dlWriter{ResponseRecorder: httptest.NewRecorder()}
	if f, _ = relay(t, g, g.chatDialect(), w, "data: {\"choices\":[]}\n\n"); f != faultTransport {
		t.Fatalf("truncated stream: %v", f)
	}
}

func TestSSEEventNameLastWinsAndIsValidated(t *testing.T) {
	g := &Gateway{idleTimeout: time.Minute}
	d := g.anthropicDialect()
	data := "data: {\"type\":\"message_stop\"}\n\n"
	for _, c := range []struct{ in, want string }{
		{"event: a\nevent: ping\n" + data, "event: ping\n"},
		{"event: ping\nevent: Evil Name\n" + data, "event: message_stop\n"}, // last is invalid: dropped, type used
		{"event: " + strings.Repeat("a", 65) + "\n" + data, "event: message_stop\n"},
	} {
		w := &dlWriter{ResponseRecorder: httptest.NewRecorder()}
		f, _ := relay(t, g, d, w, c.in)
		out := w.Body.String()
		if f != faultOK || !strings.HasPrefix(out, c.want) || strings.Contains(out, "Evil") || strings.Contains(out, "aaaa") {
			t.Errorf("%q -> %v %q", c.in, f, out)
		}
	}
}

func TestMessagesRejectUnknownNestedKeys(t *testing.T) {
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("must not reach upstream") })
	for name, body := range map[string]string{
		"message key": `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"hi","user_id":"U"}]}`,
		"tool key": `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"t",` +
			`"input_schema":{"type":"object"},"metadata":{"u":1}}]}`,
		"tool_choice key": `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"tool_choice":{"type":"auto","user":"u"}}`,
		"cache_control": `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[{"type":"text","text":"x",` +
			`"cache_control":{"type":"ephemeral","user":"u"}}]}]}`,
		"nested result": `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t",` +
			`"content":[{"type":"text","text":"x","citations":[]}]}]}]}`,
	} {
		if code, _ := post(t, url, "/v1/messages", body); code != 400 {
			t.Errorf("%s: status %d", name, code)
		}
	}
}

func TestMessagesForwardedBodyIsRebuilt(t *testing.T) {
	got := make(chan string, 1)
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"type":"message","content":[],"usage":{"input_tokens":1,"output_tokens":1}}`)
	})
	body := `{"model":"chat","max_tokens":8,"system":[{"type":"text","text":"s","cache_control":{"type":"ephemeral"}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"get_w","input":{"a":1}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":[{"type":"text","text":"boom"}]}]}],` +
		`"tools":[{"name":"get_w","description":"d","input_schema":{"type":"object"},"type":"custom","cache_control":{"type":"ephemeral"}}],` +
		`"tool_choice":{"type":"auto","disable_parallel_tool_use":true}}`
	if code, b := post(t, url, "/v1/messages", body); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	up := <-got
	for _, want := range []string{
		`"cache_control":{"type":"ephemeral"}`,
		`"disable_parallel_tool_use":true`,
		`"is_error":true`,
		`"input":{"a":1}`,
		`"text":"boom"`,
		`"model":"engine-model"`,
	} {
		if !strings.Contains(up, want) {
			t.Errorf("missing %s in %s", want, up)
		}
	}
}

func TestShutdownRejectsQueuedWaitersAndLetsRunningFinish(t *testing.T) {
	hold := make(chan struct{})
	started := make(chan struct{}, 2)
	url, a, g := setupG(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-hold
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	})
	first := make(chan int, 1)
	go func() {
		code, _ := post(t, url, "/v1/chat/completions", chatBody)
		first <- code
	}()
	<-started
	type result struct {
		code int
		retr string
	}
	second := make(chan result, 1)
	go func() {
		req, _ := http.NewRequest("POST", url+"/v1/chat/completions", strings.NewReader(chatBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("X-User-ID", "user-02")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			second <- result{}
			return
		}
		resp.Body.Close()
		second <- result{resp.StatusCode, resp.Header.Get("Retry-After")}
	}()
	waitQueued(t, g, 1)
	g.BeginShutdown()
	if r := <-second; r.code != 503 || r.retr == "" {
		t.Fatalf("queued waiter: %+v", r)
	}
	waitEvent(t, a, func(e event.Event) bool {
		return e.Type == "request.rejected" && e.Outcome == "shutting_down" && e.Status == 503 && e.SubUser == "user-02"
	})
	if code, _ := post(t, url, "/v1/chat/completions", chatBody); code != 503 {
		t.Fatalf("new request during shutdown: %d", code)
	}
	close(hold)
	if code := <-first; code != 200 {
		t.Fatalf("running request must finish: %d", code)
	}
}

// The HTTP client wraps transport errors in *url.Error; a full tunnel must still be
// recognised as local saturation and never counted as a node failure.
func TestTunnelCapacityIsNotANodeFailure(t *testing.T) {
	wrapped := &url.Error{Op: "Post", URL: "https://agent.invalid/v1/messages", Err: tunnel.ErrCapacity}
	if !isCapacityError(wrapped) {
		t.Fatal("wrapped tunnel capacity error not recognised")
	}
	if isCapacityError(errors.New("connection refused")) {
		t.Fatal("ordinary transport error treated as capacity")
	}
}
