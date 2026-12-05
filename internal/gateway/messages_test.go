package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// messagesEngine answers /v1/messages like an engine and records the last body it saw.
func messagesEngine() (http.HandlerFunc, func() map[string]json.RawMessage) {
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
			io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":"+
				"{\"model\":\"engine-model\",\"usage\":{\"input_tokens\":1}}}\n\n")
			io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"engine-model","content":[],`+
			`"usage":{"input_tokens":1,"output_tokens":1}}`)
	}
	return h, func() map[string]json.RawMessage {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func TestMessagesTopLevelAndBlockStrictness(t *testing.T) {
	h, last := messagesEngine()
	url, audit := setup(t, h)
	base := `"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"hi"}]`
	for _, tc := range []struct {
		name, body string
		code       int
		ignored    string
	}{
		{"unknown top-level field", `{` + base + `,"brand_new":{"a":1}}`, 200, "brand_new"},
		{"output_config", `{` + base + `,"output_config":{"effort":"high"}}`, 200, "output_config"},
		{"unknown block field", `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[` +
			`{"type":"text","text":"x","evil":1}]}]}`, 400, ""},
		{"unknown message field", `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"x","evil":1}]}`, 400, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audit.mu.Lock()
			before := len(audit.events)
			audit.mu.Unlock()
			code, body := post(t, url, "/v1/messages", tc.body)
			if code != tc.code {
				t.Fatal(code, body)
			}
			if code != 200 {
				return
			}
			if _, ok := last()["brand_new"]; ok {
				t.Fatal("unknown field forwarded")
			}
			audit.mu.Lock()
			defer audit.mu.Unlock()
			for _, e := range audit.events[before:] {
				if e.Type == "inference.accepted" && e.IgnoredFields != tc.ignored {
					t.Errorf("ignored_fields %q, want %q", e.IgnoredFields, tc.ignored)
				}
			}
		})
	}
}

func TestMessagesSystemRoleMergedAfterSystemField(t *testing.T) {
	h, last := messagesEngine()
	url, _ := setup(t, h)
	body := `{"model":"chat","max_tokens":8,"system":"first","messages":[{"role":"user","content":"hi"},` +
		`{"role":"system","content":[{"type":"text","text":"second","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"system","content":"third"}]}`
	if code, b := post(t, url, "/v1/messages", body); code != 200 {
		t.Fatal(code, b)
	}
	got := last()
	if s := string(got["messages"]); strings.Contains(s, "system") || strings.Contains(s, "second") {
		t.Fatal("system message forwarded in messages:", s)
	}
	s := string(got["system"])
	if i, j, k := strings.Index(s, "first"), strings.Index(s, "second"), strings.Index(s, "third"); i < 0 || i >= j || j >= k {
		t.Fatal("system order wrong:", s)
	}
	only := `{"model":"chat","max_tokens":8,"messages":[{"role":"system","content":"only"}]}`
	if code, _ := post(t, url, "/v1/messages", only); code != 400 {
		t.Fatal("system-only conversation accepted:", code)
	}
}

// The fixture is a request body recorded from Claude Code 2.1.337 (prompt texts shortened).
func TestMessagesClaudeCodeFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/claude-code-2.1.337.json")
	if err != nil {
		t.Fatal(err)
	}
	h, last := messagesEngine()
	up := httptest.NewServer(h)
	defer up.Close()
	c := cfg(node("n", up.URL))
	c.MaxBodyBytes = 1 << 20
	audit := &memoryAudit{}
	g, err := New(c, audit)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	gs := httptest.NewServer(g.Handler())
	defer gs.Close()
	if code, b := post(t, gs.URL, "/v1/messages", string(raw)); code != 200 {
		t.Fatal(code, b)
	}
	got := last()
	for _, k := range []string{"metadata", "thinking", "context_management", "output_config"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s forwarded", k)
		}
	}
	if strings.Contains(string(got["tools"]), "defer_loading") {
		t.Error("defer_loading forwarded")
	}
	var msgs []struct {
		Role string `json:"role"`
	}
	if json.Unmarshal(got["messages"], &msgs) != nil || len(msgs) != 1 || msgs[0].Role != "user" {
		t.Errorf("messages not reduced to the user turn: %s", got["messages"])
	}
	if !strings.Contains(string(got["system"]), "Environment") {
		t.Errorf("system message not merged: %s", got["system"])
	}
	audit.mu.Lock()
	defer audit.mu.Unlock()
	for _, e := range audit.events {
		if e.Type == "inference.accepted" && e.IgnoredFields != "context_management,metadata,output_config,thinking" {
			t.Errorf("ignored_fields %q", e.IgnoredFields)
		}
	}
}
