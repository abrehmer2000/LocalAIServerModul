package gateway

import (
	"context"
	"crypto/tls"
	"io"
	"localaiserver/internal/config"
	"localaiserver/internal/management"
	"localaiserver/internal/pool"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCancelWhileQueuedIsAudited(t *testing.T) {
	hold := make(chan struct{})
	started := make(chan struct{}, 4)
	url, a, g := setupG(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	})
	defer close(hold)
	go func() {
		if resp, err := request(url, testKey, "user-01", `{"model":"chat","messages":[{"role":"user","content":"x"}]}`); err == nil {
			resp.Body.Close()
		}
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", url+"/v1/messages", strings.NewReader(msgReq+`}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("X-User-ID", "user-02")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	waitQueued(t, g, 1)
	cancel()
	<-done
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		for _, e := range a.events {
			if e.Type == "request.rejected" && e.Status == 499 && e.Outcome == "client_cancelled" && e.SubUser == "user-02" {
				a.mu.Unlock()
				return
			}
		}
		a.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("cancelled queued request left no audit event")
}

func TestAffinityHeaderNotSentToStaticNode(t *testing.T) {
	got := make(chan string, 1)
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get(management.AffinityHeader)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	})
	body := `{"model":"chat","messages":[{"role":"user","content":"secret prompt text"}]}`
	resp, err := request(url, testKey, "user-01", body)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if h := <-got; h != "" {
		t.Fatalf("static node received affinity header %q", h)
	}
	if h := upstreamHeaders(&pool.Node{}, "abc"); h.Get(management.AffinityHeader) != "" {
		t.Fatalf("non-agent node got header")
	}
}

func TestAffinityHashDialects(t *testing.T) {
	h := func(body string) string { x, _ := analyze("m", "k\x00u", []byte(body)); return x }
	oa := func(first string, extra string) string {
		return h(`{"messages":[{"role":"system","content":"S"},{"role":"user","content":"` + first + `"}` + extra + `]}`)
	}
	if oa("a", "") == oa("b", "") {
		t.Fatal("openai: different first user message must differ")
	}
	if oa("a", "") != oa("a", `,{"role":"assistant","content":"x"},{"role":"user","content":"y"}`) {
		t.Fatal("openai: growing conversation must keep hash")
	}
	an := func(first string, extra string) string {
		return h(`{"system":"S","messages":[{"role":"user","content":"` + first + `"}` + extra + `]}`)
	}
	if an("a", "") == an("b", "") {
		t.Fatal("anthropic: different first user message must differ")
	}
	if an("a", "") != an("a", `,{"role":"assistant","content":"x"},{"role":"user","content":"y"}`) {
		t.Fatal("anthropic: growing conversation must keep hash")
	}
}

func TestEstimateIgnoresToolSchemaSyntax(t *testing.T) {
	props := strings.Repeat(`"p":{"type":"string"},`, 2000)
	body := `{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f","parameters":{"type":` +
		`"object","properties":{` + props + `"z":{}}}}}]}`
	_, tok := analyze("m", "w", []byte(body))
	if tok > 5000 || tok >= len(body)/4/2 {
		t.Fatalf("estimate %d too high for body of %d bytes", tok, len(body))
	}
}

func TestAcquireFailureMapping(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{pool.ErrQueueFull, 429, "model_busy"},
		{pool.ErrWaitTimeout, 429, "model_busy"},
		{pool.ErrUnavailable, 503, "model_unavailable"},
		{context.Canceled, 499, "client_cancelled"},
	} {
		if s, code, _, _ := acquireFailure(c.err); s != c.status || code != c.code {
			t.Errorf("%v: %d %s", c.err, s, code)
		}
	}
}

func TestBackgroundYieldsToInteractive(t *testing.T) {
	hold := make(chan struct{})
	order := make(chan string, 4)
	url, _, g := setupG(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		order <- string(b)
		if strings.Contains(string(b), "HOLD") {
			<-hold
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	})
	send := func(mark, prio string) {
		req, _ := http.NewRequest(
			"POST",
			url+"/v1/chat/completions",
			strings.NewReader(`{"model":"chat","messages":[{"role":"user","content":"`+mark+`"}]}`),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("X-User-ID", "user-01")
		if prio != "" {
			req.Header.Set("X-Priority", prio)
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	go send("HOLD", "")
	if m := <-order; !strings.Contains(m, "HOLD") {
		t.Fatal(m)
	}
	go send("BG", "background")
	waitQueued(t, g, 1)
	go send("INTERACTIVE", "")
	waitQueued(t, g, 2)
	close(hold)
	if m := <-order; !strings.Contains(m, "INTERACTIVE") {
		t.Fatalf("background served first: %s", m)
	}
}

func TestMessagesNestedValidation(t *testing.T) {
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("must not reach upstream") })
	pre := `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[`
	for name, blk := range map[string]string{
		"image in tool_result": `{"type":"tool_result","tool_use_id":"t","content":[{"type":"image","source":{}}]}`,
		"unknown key":          `{"type":"text","text":"x","extra":1}`,
		"tool_result key":      `{"type":"tool_result","tool_use_id":"t","content":"x","bogus":1}`,
		"nested tool_result":   `{"type":"tool_result","tool_use_id":"t","content":[{"type":"tool_result","tool_use_id":"u","content":"x"}]}`,
	} {
		code, b := post(t, url, "/v1/messages", pre+blk+`]}]}`)
		if code != 400 || strings.Contains(b, "block") || strings.Contains(b, "field") {
			t.Errorf("%s: %d %s", name, code, b)
		}
	}
}

func TestMessagesNestedAccepted(t *testing.T) {
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"type":"message","content":[],"usage":{}}`)
	})
	body := `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","is_error":` +
		`false,"content":[{"type":"text","text":"x","cache_control":{"type":"ephemeral"}}]}]}]}`
	if code, b := post(t, url, "/v1/messages", body); code != 200 {
		t.Fatal(code, b)
	}
}

func TestToolRoleAcceptsTextParts(t *testing.T) {
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	})
	body := `{"model":"chat","messages":[{"role":"user","content":"hi"},{"role":"tool","tool_call_id":"c1","content":[{"type":"text",` +
		`"text":"r"}]}]}`
	if code, b := post(t, url, "/v1/chat/completions", body); code != 200 {
		t.Fatal(code, b)
	}
}

func TestMessagesStreamAbortIsAuditedFailed(t *testing.T) {
	url, a := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"usage\":{}}}\n\n")
	})
	code, body := post(t, url, "/v1/messages", msgReq+`,"stream":true}`)
	if code != 200 || !strings.Contains(body, "Inference stream interrupted") {
		t.Fatal(code, body)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if l := a.events[len(a.events)-1]; l.Type != "inference.failed" || l.Outcome != "stream_interrupted" {
		t.Fatalf("%+v", l)
	}
}

func TestUpstreamHeadersAffinityOnlyForAgents(t *testing.T) {
	p, err := pool.New([]config.Node{{ID: "static", URL: "http://127.0.0.1:1", Model: "m", UpstreamModel: "m", Revision: "r", Capacity: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	agent := config.Node{
		ID:            "agent",
		URL:           "https://agent.invalid",
		Model:         "m",
		UpstreamModel: "m",
		Revision:      "r",
		Capacity:      1,
		Connection:    "outbound",
	}
	if err = p.AddDynamic(agent, &tls.Config{MinVersion: tls.VersionTLS12}, func() pool.Auth { return pool.AuthYes }); err != nil {
		t.Fatal(err)
	}
	p.Heartbeat("agent", true, time.Minute)
	for id, want := range map[string]string{"static": "", "agent": "hash"} {
		n, release := p.AcquireID(id)
		if n == nil {
			t.Fatalf("node %s not acquirable", id)
		}
		got := upstreamHeaders(n, "hash").Get(management.AffinityHeader)
		release(pool.OutcomeOK)
		if got != want {
			t.Errorf("%s: header %q, want %q", id, got, want)
		}
	}
	n, release := p.AcquireID("agent")
	defer release(pool.OutcomeOK)
	if upstreamHeaders(n, "").Get(management.AffinityHeader) != "" {
		t.Error("empty affinity must not set the header")
	}
}
