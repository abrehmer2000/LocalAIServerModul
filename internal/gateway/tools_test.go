package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func post(t *testing.T, base, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", base+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("X-User-ID", "user-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func setup(t *testing.T, h http.HandlerFunc) (string, *memoryAudit) {
	t.Helper()
	url, a, _ := setupG(t, h)
	return url, a
}

// setupG is setup that also returns the gateway (for pool snapshots and shutdown).
func setupG(t *testing.T, h http.HandlerFunc) (string, *memoryAudit, *Gateway) {
	t.Helper()
	up := httptest.NewServer(h)
	t.Cleanup(up.Close)
	a := &memoryAudit{}
	g, err := New(cfg(node("n", up.URL)), a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	return s.URL, a, g
}

// waitQueued blocks until n requests wait in the model queue.
func waitQueued(t *testing.T, g *Gateway, n int) {
	t.Helper()
	for i := 0; i < 600; i++ {
		if g.pool.Snapshot()[0].Queued == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("queued != %d: %+v", n, g.pool.Snapshot())
}

func lastEvent(a *memoryAudit) (e struct {
	Type         string
	Prompt, Comp int64
}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.events[len(a.events)-1]
	e.Type = l.Type
	if l.PromptTokens != nil {
		e.Prompt = *l.PromptTokens
	}
	if l.CompletionTokens != nil {
		e.Comp = *l.CompletionTokens
	}
	return
}

const toolReq = `{"model":"chat","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]},` +
	`{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"get_w","arguments":"{}"}}]},` +
	`{"role":"tool","tool_call_id":"c1","content":"sunny"}],` +
	`"tools":[{"type":"function","function":{"name":"get_w","description":"d","parameters":{"type":"object"}}}],` +
	`"tool_choice":"auto","parallel_tool_calls":false}`

func TestToolCallingForwarded(t *testing.T) {
	var got string
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c2","type":"function","function":{"name":`+
			`"get_w","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	})
	code, body := post(t, url, "/v1/chat/completions", toolReq)
	if code != 200 || !strings.Contains(body, `"finish_reason":"tool_calls"`) {
		t.Fatal(code, body)
	}
	for _, s := range []string{`"tools":[`, `"tool_choice":"auto"`, `"parallel_tool_calls":false`, `"tool_call_id":"c1"`, `"tool_calls":[`} {
		if !strings.Contains(got, s) {
			t.Fatalf("upstream missing %s: %s", s, got)
		}
	}
}

func TestToolValidation(t *testing.T) {
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("must not reach upstream") })
	for name, body := range map[string]string{
		"bad tool name": strings.Replace(toolReq, `"name":"get_w","description"`, `"name":"bad name!","description"`, 1),
		"image part":    `{"model":"chat","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`,
		"tool no id":    `{"model":"chat","messages":[{"role":"tool","content":"x"}]}`,
		"bad choice":    strings.Replace(toolReq, `"auto"`, `"sometimes"`, 1),
	} {
		if code, _ := post(t, url, "/v1/chat/completions", body); code != 400 {
			t.Errorf("%s: status %d", name, code)
		}
	}
}

func TestToolCallStreamPassThrough(t *testing.T) {
	url, a := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c\",\"function\":{\"name\":\"get_w\","+
			"\"arguments\":\"{\"}}]}}],\"usage\":null}\n\n")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	})
	code, body := post(t, url, "/v1/chat/completions", strings.Replace(toolReq, `"tool_choice"`, `"stream":true,"tool_choice"`, 1))
	if code != 200 || !strings.Contains(body, `"tool_calls":[{"index":0`) || !strings.Contains(body, `"finish_reason":"tool_calls"`) {
		t.Fatal(code, body)
	}
	if l := lastEvent(a); l.Type != "inference.completed" || l.Prompt != 7 {
		t.Fatalf("%+v", l)
	}
}

const msgReq = `{"model":"chat","max_tokens":64,"system":[{"type":"text","text":"s"}],"metadata":{"user_id":"SECRET_UID"},` +
	`"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"get_w","input":{}}]},` +
	`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"sunny"}]}],` +
	`"tools":[{"name":"get_w","description":"d","input_schema":{"type":"object"}}],"tool_choice":{"type":"auto"}`

func TestMessagesNonStream(t *testing.T) {
	var got, path string
	url, a := setup(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, path = string(b), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"engine-model","content":[{"type":"text","text":"ok"}],`+
			`"stop_reason":"end_turn","usage":{"input_tokens":11,"output_tokens":4}}`)
	})
	code, body := post(t, url, "/v1/messages", msgReq+`,"thinking":{"type":"enabled","budget_tokens":1024},"top_k":5,"context_management":{}}`)
	if code != 200 || !strings.Contains(body, `"model":"chat"`) || path != "/v1/messages" {
		t.Fatal(code, body, path)
	}
	if strings.Contains(got, "SECRET_UID") || strings.Contains(got, "metadata") || strings.Contains(got, "thinking") ||
		strings.Contains(got, "top_k") || !strings.Contains(got, `"model":"engine-model"`) {
		t.Fatal("upstream body wrong: ", got)
	}
	if l := lastEvent(a); l.Type != "inference.completed" || l.Prompt != 11 || l.Comp != 4 {
		t.Fatalf("%+v", l)
	}
}

func TestMessagesStream(t *testing.T) {
	url, a := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"model\":\"engine-model\","+
			"\"usage\":{\"input_tokens\":9,\"output_tokens\":1}}}\n\n")
		io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":"+
			"\"text_delta\",\"text\":\"hi\"}}\n\n")
		io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":"+
			"{\"output_tokens\":5}}\n\n")
		io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	})
	code, body := post(t, url, "/v1/messages", msgReq+`,"stream":true}`)
	if code != 200 || !strings.Contains(body, `"model":"chat"`) || strings.Contains(body, "engine-model") ||
		!strings.Contains(body, "event: message_stop") || !strings.Contains(body, "text_delta") {
		t.Fatal(code, body)
	}
	if l := lastEvent(a); l.Type != "inference.completed" || l.Prompt != 9 || l.Comp != 5 {
		t.Fatalf("%+v", l)
	}
}

func TestMessagesValidation(t *testing.T) {
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("must not reach upstream") })
	for name, body := range map[string]string{
		"unknown block": `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[{"type":"text","text":"x","bogus":5}]}]}`,
		"image block":   `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[{"type":"image","source":{}}]}]}`,
		"no max_tokens": `{"model":"chat","messages":[{"role":"user","content":"x"}]}`,
		"bad role":      `{"model":"chat","max_tokens":8,"messages":[{"role":"tool","content":"x"}]}`,
	} {
		code, b := post(t, url, "/v1/messages", body)
		if code != 400 || !strings.Contains(b, `"type":"error"`) || !strings.Contains(b, "invalid_request_error") {
			t.Errorf("%s: %d %s", name, code, b)
		}
	}
	if code, b := post(t, url, "/v1/messages/count_tokens", msgReq+`}`); code != 200 || !strings.Contains(b, "input_tokens") {
		t.Error(code, b)
	}
}
