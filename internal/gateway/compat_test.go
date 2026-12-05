package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// captureEngine answers like a minimal engine and records the last request body it received.
func captureEngine(t *testing.T) (http.HandlerFunc, func() map[string]json.RawMessage) {
	t.Helper()
	var mu sync.Mutex
	var last map[string]json.RawMessage
	h := func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		last = m
		mu.Unlock()
		if string(m["stream"]) == "true" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"a"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}
	return h, func() map[string]json.RawMessage { mu.Lock(); defer mu.Unlock(); return last }
}

func TestOpenWebUIFixtures(t *testing.T) {
	files, _ := filepath.Glob("testdata/openwebui/*.json")
	if len(files) == 0 {
		t.Fatal("no fixtures")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			h, last := captureEngine(t)
			url, a := setup(t, h)
			body, _ := os.ReadFile(f)
			code, out := post(t, url, "/v1/chat/completions", string(body))
			if code != 200 {
				t.Fatalf("%d %s", code, out)
			}
			up := last()
			for _, k := range append(ignoredChatFields(), "user", "metadata") {
				if _, ok := up[k]; ok {
					t.Errorf("%s forwarded upstream", k)
				}
			}
			var in map[string]json.RawMessage
			_ = json.Unmarshal(body, &in)
			for _, k := range []string{"min_p", "top_k", "repeat_penalty", "logit_bias", "continue_final_message", "add_generation_prompt"} {
				if _, want := in[k]; want && up[k] == nil {
					t.Errorf("%s not forwarded", k)
				}
			}
			assertIgnoredAudited(t, a, in)
		})
	}
}

func assertIgnoredAudited(t *testing.T, a *memoryAudit, in map[string]json.RawMessage) {
	t.Helper()
	var want []string
	for _, k := range []string{"metadata", "prompt_cache_key", "reasoning_effort", "safety_identifier", "service_tier", "store", "verbosity"} {
		if _, ok := in[k]; ok {
			want = append(want, k)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.events {
		if e.Type == "inference.accepted" && e.IgnoredFields != strings.Join(want, ",") {
			t.Errorf("ignored_fields %q, want %v", e.IgnoredFields, want)
		}
	}
}

func TestResponseFormatNormalized(t *testing.T) {
	h, last := captureEngine(t)
	url, _ := setup(t, h)
	base := `{"model":"chat","messages":[{"role":"user","content":"x"}],"max_tokens":8,"response_format":`
	if code, b := post(t, url, "/v1/chat/completions", base+`{"type":"text","extra":1}}`); code != 200 {
		t.Fatal(code, b)
	}
	if _, ok := last()["response_format"]; ok {
		t.Error("text format forwarded")
	}
	if code, b := post(t, url, "/v1/chat/completions", base+`{"type":"json_object","extra":1}}`); code != 200 {
		t.Fatal(code, b)
	}
	if got := string(last()["response_format"]); got != `{"type":"json_object"}` {
		t.Errorf("got %s", got)
	}
}

func TestContinueFinalMessageImpliesNoGenerationPrompt(t *testing.T) {
	h, last := captureEngine(t)
	url, _ := setup(t, h)
	code, b := post(t, url, "/v1/chat/completions",
		`{"model":"chat","messages":[{"role":"user","content":"x"},{"role":"assistant","content":"y"}],`+
			`"max_tokens":8,"continue_final_message":true}`)
	if code != 200 || string(last()["add_generation_prompt"]) != "false" {
		t.Fatal(code, b, string(last()["add_generation_prompt"]))
	}
}

func TestChatRejectsNamingField(t *testing.T) {
	h, _ := captureEngine(t)
	url, a := setup(t, h)
	pre := `{"model":"chat","messages":[{"role":"user","content":"x"}],`
	for _, tt := range []struct{ name, body, param string }{
		{"unknown", pre + `"bogus_field":1}`, "bogus_field"},
		{"min_p range", pre + `"min_p":2}`, "min_p"},
		{"top_k range", pre + `"top_k":-1}`, "top_k"},
		{"top_k type", pre + `"top_k":"x"}`, "top_k"},
		{"repeat_penalty", pre + `"repeat_penalty":0}`, "repeat_penalty"},
		{"logit_bias key", pre + `"logit_bias":{"abc":1}}`, "logit_bias"},
		{"logit_bias value", pre + `"logit_bias":{"1":101}}`, "logit_bias"},
		{"response_format type", pre + `"response_format":{"type":"xml"}}`, "response_format.type"},
		{"json_schema missing", pre + `"response_format":{"type":"json_schema"}}`, "response_format.json_schema"},
		{"temperature", pre + `"temperature":9}`, "temperature"},
		{"n", pre + `"n":2}`, "n"},
		{"messages", `{"model":"chat","messages":[]}`, "messages"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, b := post(t, url, "/v1/chat/completions", tt.body)
			var out struct {
				Error struct{ Message, Param string }
			}
			_ = json.Unmarshal([]byte(b), &out)
			if code != 400 || out.Error.Param != tt.param || !strings.Contains(out.Error.Message, tt.param) {
				t.Errorf("%d %s", code, b)
			}
		})
	}
	// A hostile field name is rejected but never echoed.
	code, b := post(t, url, "/v1/chat/completions", pre+`"<script>x</script>":1}`)
	if code != 400 || strings.Contains(b, "script") {
		t.Errorf("%d %s", code, b)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.events {
		if e.Type == "request.rejected" && e.Outcome != "invalid_request" {
			t.Errorf("outcome %q", e.Outcome)
		}
	}
}

func TestMessagesAcceptsXAPIKey(t *testing.T) {
	h, _ := captureEngine(t)
	url, _ := setup(t, h)
	do := func(path string, hdr map[string]string) int {
		req, _ := http.NewRequest("POST", url+path, strings.NewReader(msgReq+`}`))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := do("/v1/messages", map[string]string{"x-api-key": testKey}); c == 401 {
		t.Errorf("x-api-key on messages: %d", c)
	}
	if c := do("/v1/messages", map[string]string{"x-api-key": "wrong"}); c != 401 {
		t.Errorf("wrong key: %d", c)
	}
	if c := do("/v1/chat/completions", map[string]string{"x-api-key": testKey}); c != 401 {
		t.Errorf("x-api-key must not work on chat: %d", c)
	}
}

func TestCountTokens(t *testing.T) {
	h, _ := captureEngine(t)
	url, a := setup(t, h)
	code, b := post(t, url, "/v1/messages/count_tokens",
		`{"model":"chat","system":"`+strings.Repeat("a", 400)+`","messages":[{"role":"user","content":"hello"}]}`)
	var out struct {
		InputTokens int `json:"input_tokens"`
	}
	_ = json.Unmarshal([]byte(b), &out)
	if code != 200 || out.InputTokens != 102 {
		t.Fatal(code, b)
	}
	if e := lastEvent(a); e.Type != "tokens.counted" || e.Prompt != 102 {
		t.Errorf("%+v", e)
	}
	if code, b = post(t, url, "/v1/messages/count_tokens", `{"model":"chat","messages":[]}`); code != 400 {
		t.Error(code, b)
	}
}

func TestStatusAuditThrottled(t *testing.T) {
	h, _ := captureEngine(t)
	_, a, g := setupG(t, h)
	clock := time.Now()
	g.now = func() time.Time { return clock }
	get := func() {
		req := httptest.NewRequest("GET", "/v1/status", nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		w := httptest.NewRecorder()
		g.Handler().ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	count := func() (n int) {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, e := range a.events {
			if e.Type == "status.viewed" {
				n++
			}
		}
		return
	}
	get()
	get()
	clock = clock.Add(30 * time.Second)
	get()
	if count() != 1 {
		t.Fatalf("got %d audited reads in one minute", count())
	}
	clock = clock.Add(31 * time.Second)
	get()
	if count() != 2 {
		t.Fatalf("got %d", count())
	}
}

// TestRealLlamaServer runs the fixtures through the gateway against a real llama-server
// (KIB_LLAMA_URL, e.g. http://127.0.0.1:18090); it is skipped when the variable is unset.
func TestRealLlamaServer(t *testing.T) {
	base := os.Getenv("KIB_LLAMA_URL")
	if base == "" {
		t.Skip("KIB_LLAMA_URL not set")
	}
	a := &memoryAudit{}
	c := cfg(node("n", base))
	c.MaxBodyBytes = 1 << 20
	c.TimeoutSeconds = 60
	g, err := New(c, a)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()
	files, _ := filepath.Glob("testdata/openwebui/*.json")
	for _, f := range files {
		body, _ := os.ReadFile(f)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "POST", s.URL+"/v1/chat/completions", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if resp.StatusCode != 200 {
			t.Errorf("%s: %d %s", filepath.Base(f), resp.StatusCode, out)
		}
		t.Logf("%s: 200 %.100s", filepath.Base(f), out)
	}
}

func TestMessagesRejectsNamingField(t *testing.T) {
	h, _ := captureEngine(t)
	url, _ := setup(t, h)
	pre := `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"x"}],`
	for _, tt := range []struct{ name, body, param string }{
		{"unknown", pre + `"bogus_field":1}`, "bogus_field"},
		{"temperature", pre + `"temperature":9}`, "temperature"},
		{"tool_choice", pre + `"tool_choice":{"type":"x"}}`, "tool_choice"},
		{"max_tokens", `{"model":"chat","max_tokens":0,"messages":[{"role":"user","content":"x"}]}`, "max_tokens"},
		{"message", `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"x"},{"role":"bot","content":"y"}]}`, "messages[1]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, b := post(t, url, "/v1/messages", tt.body)
			var out struct {
				Error struct{ Message, Param string }
			}
			_ = json.Unmarshal([]byte(b), &out)
			if code != 400 || out.Error.Param != tt.param || !strings.Contains(out.Error.Message, tt.param) {
				t.Errorf("%d %s", code, b)
			}
		})
	}
	code, b := post(t, url, "/v1/messages", pre+`"<script>x</script>":1}`)
	if code != 400 || strings.Contains(b, "script") {
		t.Errorf("%d %s", code, b)
	}
}
