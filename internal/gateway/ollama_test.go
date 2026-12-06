package gateway

import (
	"bufio"
	"fmt"
	"io"
	"localaiserver/internal/catalog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ollamaServer starts a gateway over a fake engine; the returned pointer holds the last chat body the engine got.
func ollamaServer(t *testing.T) (url string, upstreamBody *atomic.Value) {
	t.Helper()
	last := &atomic.Value{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last.Store(string(b))
		if r.URL.Path == "/v1/embeddings" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"model":"x","usage":{"prompt_tokens":4},"data":[{"embedding":[0.5,0.25],"index":0,"object":"embedding"}]}`)
			return
		}
		if strings.Contains(string(b), `"tools"`) && strings.Contains(string(b), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"wetter\","+
				"\"arguments\":\"{\\\"ort\\\":\"}}]}}]}\n\ndata: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":"+
				"{\"arguments\":\"\\\"Köln\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		if strings.Contains(string(b), `"tools"`) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function",`+
				`"function":{"name":"wetter","arguments":"{\"ort\":\"Köln\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		if strings.Contains(string(b), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hal\"}}]}\n\n"+
				"data: {\"choices\":[{\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"length\"}]}\n\n"+
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"engine-model","choices":[{"message":{"role":"assistant","content":"Hallo"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
	}))
	t.Cleanup(up.Close)
	en := node("e", up.URL)
	en.Model = catalog.LocalEmbeddingAlias
	en.Embedding = true
	g, err := New(cfg(node("a", up.URL), en), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	return s.URL, last
}

func ollamaGet(t *testing.T, url, path, key string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url+path, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestOllamaChatNonStreaming(t *testing.T) {
	url, up := ollamaServer(t)
	status, body, err := postJSON(url, "/api/chat", testKey,
		`{"model":"chat","stream":false,"format":"json","messages":[{"role":"user","content":"Hi"}],`+
			`"options":{"temperature":0.2,"num_predict":7,"stop":["x"]}}`)
	if err != nil || status != 200 {
		t.Fatal(status, body, err)
	}
	for _, w := range []string{
		`"message":{"content":"Hallo","role":"assistant"}`, `"done":true`, `"done_reason":"stop"`, `"prompt_eval_count":5`, `"eval_count":2`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("%s fehlt in %s", w, body)
		}
	}
	sent, _ := up.Load().(string)
	for _, w := range []string{`"max_tokens":7`, `"temperature":0.2`, `"json_object"`, `"stop":["x"]`} {
		if !strings.Contains(sent, w) {
			t.Errorf("%s fehlt im Upstream %s", w, sent)
		}
	}
}

func TestOllamaChatStreaming(t *testing.T) {
	url, _ := ollamaServer(t)
	status, body, _ := postJSON(url, "/api/chat", testKey, `{"model":"chat","messages":[{"role":"user","content":"Hi"}]}`)
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if status != 200 || len(lines) != 3 {
		t.Fatal(status, body)
	}
	if !strings.Contains(lines[0], `"content":"Hal"`) || !strings.Contains(lines[0], `"done":false`) {
		t.Error(lines[0])
	}
	for _, w := range []string{`"done":true`, `"done_reason":"length"`, `"prompt_eval_count":5`, `"eval_count":2`} {
		if !strings.Contains(lines[2], w) {
			t.Errorf("%s fehlt in %s", w, lines[2])
		}
	}
}

func TestOllamaGenerateEmbedAndRejections(t *testing.T) {
	url, up := ollamaServer(t)
	_, body, _ := postJSON(url, "/api/generate", testKey, `{"model":"chat","prompt":"P","system":"S","stream":false}`)
	if sent, _ := up.Load().(string); !strings.Contains(body, `"response":"Hallo"`) || !strings.Contains(sent, `"role":"system"`) {
		t.Error(body, sent)
	}
	status, body, _ := postJSON(url, "/api/embed", testKey, `{"model":"local-embedding-gguf","input":"a"}`)
	if status != 200 || !strings.Contains(body, `"embeddings":[[0.5,0.25]]`) {
		t.Error(status, body)
	}
	for _, bad := range []string{`{"model":"chat","messages":[{"role":"user","content":"x","images":["AAAA"]}]}`,
		`{"model":"chat","messages":[{"role":"user","content":"x"}],"tools":[{"type":"function"}]}`} {
		if status, body, _ = postJSON(url, "/api/chat", testKey, bad); status != 400 || !strings.Contains(body, `{"error":"`) {
			t.Error(status, body)
		}
	}
}

func TestOllamaAuthAndRoutes(t *testing.T) {
	url, _ := ollamaServer(t)
	if status, _, _ := postJSON(url, "/api/chat", "", `{"model":"chat","messages":[]}`); status != 401 {
		t.Error("chat ohne Schlüssel", status)
	}
	if status, _, _ := postJSON(url, "/api/chat", "", `kaputt`); status != 401 {
		t.Error("kaputter Body ohne Schlüssel", status)
	}
	if status, _ := ollamaGet(t, url, "/api/tags", ""); status != 401 {
		t.Error("tags ohne Schlüssel", status)
	}
	if status, body := ollamaGet(t, url, "/api/version", testKey); status != 200 || !strings.Contains(body, "(ki-basis)") {
		t.Error(status, body)
	}
	if status, body := ollamaGet(t, url, "/api/tags", testKey); status != 200 || !strings.Contains(body, `"models"`) {
		t.Error(status, body)
	}
}

func TestOllamaModelManagement(t *testing.T) {
	url, _ := ollamaServer(t)
	for _, p := range []string{"pull", "delete", "create", "copy", "push"} {
		if status, _, _ := postJSON(url, "/api/"+p, "", `kaputt`); status != 401 {
			t.Error(p, "ohne Schlüssel", status)
		}
	}
	status, body, _ := postJSON(url, "/api/pull", testKey, `{"model":"chat"}`)
	if status != 200 || body != "{\"status\":\"pulling manifest\"}\n{\"status\":\"success\"}\n" {
		t.Error("pull stream", status, body)
	}
	status, body, _ = postJSON(url, "/api/pull", testKey, `{"name":"chat","stream":false}`)
	if status != 200 || strings.TrimSpace(body) != `{"status":"success"}` {
		t.Error("pull ohne Stream", status, body)
	}
	if status, body, _ := postJSON(url, "/api/pull", testKey, `{"model":"x"}`); status != 404 ||
		!strings.Contains(body, `Modell \"x\" ist nicht freigegeben. Modelle werden im KI-Basis-Dashboard installiert.`) {
		t.Error("pull unbekannt", status, body)
	}
	if status, _, _ := postJSON(url, "/api/pull", testKey, `kaputt`); status != 400 {
		t.Error("pull kaputt", status)
	}
	for _, p := range []string{"delete", "create", "copy", "push"} {
		status, body, _ := postJSON(url, "/api/"+p, testKey, `{}`)
		if status != 403 || !strings.Contains(body, "Modellverwaltung erfolgt im KI-Basis-Dashboard.") {
			t.Error(p, status, body)
		}
	}
}

func TestOllamaModelTimestamp(t *testing.T) {
	url, _ := ollamaServer(t)
	_, body := ollamaGet(t, url, "/api/tags", testKey)
	if strings.Contains(body, "1970") || !strings.Contains(body, `"modified_at":"20`) {
		t.Error("tags", body)
	}
	status, body, _ := postJSON(url, "/api/show", testKey, `{"model":"chat"}`)
	if status != 200 || !strings.Contains(body, `"modified_at":"20`) {
		t.Error("show", status, body)
	}
}

func TestOllamaImagesBecomeDataURIs(t *testing.T) {
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	raw := []byte(`{"model":"m","messages":[{"role":"user","content":"was?","images":["` + png + `"]}]}`)
	body, _, _, _, err := ollamaBody("chat", raw, func(m string) string { return m })
	if err != nil || !strings.Contains(string(body), `"url":"data:image/png;base64,iVBOR`) {
		t.Fatal(err, string(body))
	}
}

const wetterTool = `"tools":[{"type":"function","function":{"name":"wetter","description":"d","parameters":{"type":"object"}}}]`

func TestOllamaToolsNonStreaming(t *testing.T) {
	url, up := ollamaServer(t)
	status, body, _ := postJSON(url, "/api/chat", testKey, `{"model":"chat","stream":false,`+wetterTool+`,"messages":[`+
		`{"role":"user","content":"Wetter?"},`+
		`{"role":"assistant","content":"","tool_calls":[{"function":{"name":"wetter","arguments":{"ort":"Bonn"}}}]},`+
		`{"role":"tool","tool_name":"wetter","content":"sonnig"}]}`)
	if status != 200 || !strings.Contains(body, `"tool_calls":[{"function":{"name":"wetter","arguments":{"ort":"Köln"}}}]`) {
		t.Fatal(status, body)
	}
	sent, _ := up.Load().(string)
	for _, w := range []string{`"tool_call_id":"call_1_0"`, `"arguments":"{\"ort\":\"Bonn\"}"`, `"type":"function"`} {
		if !strings.Contains(sent, w) {
			t.Errorf("%s fehlt im Upstream %s", w, sent)
		}
	}
}

func TestOllamaToolsStreamingSendOneMessage(t *testing.T) {
	url, _ := ollamaServer(t)
	_, body, _ := postJSON(url, "/api/chat", testKey, `{"model":"chat",`+wetterTool+`,"messages":[{"role":"user","content":"Wetter?"}]}`)
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"arguments":{"ort":"Köln"}`) || !strings.Contains(lines[1], `"done":true`) {
		t.Fatal(body)
	}
}

// The client announces a large body but never sends it: only a server that checks the key first can answer.
func TestOllamaBodyIsNotReadWithoutKey(t *testing.T) {
	url, _ := ollamaServer(t)
	for _, path := range []string{"/api/chat", "/api/generate", "/api/embed", "/api/embeddings", "/api/show"} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: x\r\nContent-Length: 1000000\r\n\r\n", path)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(path, err)
		}
		resp.Body.Close()
		conn.Close()
		if resp.StatusCode != 401 {
			t.Error(path, resp.StatusCode)
		}
	}
}

func TestOllamaShowPsEmbeddingsAndRoot(t *testing.T) {
	url, _ := ollamaServer(t)
	status, body, _ := postJSON(url, "/api/show", testKey, `{"model":"chat"}`)
	if status != 200 || !strings.Contains(body, `"capabilities":["completion"]`) || !strings.Contains(body, `"format":"gguf"`) {
		t.Error(status, body)
	}
	_, body, _ = postJSON(url, "/api/show", testKey, `{"name":"local-embedding-gguf"}`)
	if !strings.Contains(body, `"capabilities":["embedding"]`) {
		t.Error(body)
	}
	if status, _, _ = postJSON(url, "/api/show", testKey, `{"model":"nope"}`); status != 404 {
		t.Error(status)
	}
	if status, _, _ = postJSON(url, "/api/show", "", `{"model":"chat"}`); status != 401 {
		t.Error("show ohne Schlüssel", status)
	}
	if status, body := ollamaGet(t, url, "/api/ps", testKey); status != 200 || !strings.Contains(body, `"expires_at":"2099`) {
		t.Error(status, body)
	}
	if status, _ := ollamaGet(t, url, "/api/ps", ""); status != 401 {
		t.Error("ps ohne Schlüssel", status)
	}
	if status, body, _ := postJSON(url, "/api/embeddings", testKey, `{"model":"local-embedding-gguf","prompt":"a"}`); status != 200 ||
		!strings.Contains(body, `"embedding":[0.5,0.25]`) {
		t.Error(status, body)
	}
	if status, body := ollamaGet(t, url, "/", ""); status != 200 || body != "Ollama is running" {
		t.Error(status, body)
	}
	if resp, err := http.Get(url + "/"); err != nil || resp.Header.Get("Vary") != "Accept" {
		t.Error("Vary: Accept fehlt", err)
	} else {
		resp.Body.Close()
	}
	req, _ := http.NewRequest("GET", url+"/", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(b), "Ollama is running") {
		t.Error("Browser bekommt das Dashboard")
	}
	head, _ := http.Head(url + "/")
	if head.StatusCode != 200 {
		t.Error(head.StatusCode)
	}
	head.Body.Close()
}

func TestCapIgnored(t *testing.T) {
	var many []string
	for range 20 {
		many = append(many, "x")
	}
	if got := capIgnored(many); len(got) != 17 || got[16] != "+4" {
		t.Error(got)
	}
	if got := capIgnored(many[:16]); len(got) != 16 {
		t.Error(got)
	}
}

func TestOllamaLatestSuffix(t *testing.T) {
	url, _ := ollamaServer(t)
	_, body := ollamaGet(t, url, "/api/tags", testKey)
	if !strings.Contains(body, `"name":"chat:latest"`) || !strings.Contains(body, `"model":"chat:latest"`) {
		t.Fatal("tags ohne :latest", body)
	}
	// Names taken from /api/tags must work unchanged on every endpoint.
	status, body, _ := postJSON(url, "/api/chat", testKey,
		`{"model":"chat:latest","stream":false,"messages":[{"role":"user","content":"Hi"}]}`)
	if status != 200 || !strings.Contains(body, `"model":"chat:latest"`) {
		t.Error("chat", status, body)
	}
	if status, _, _ = postJSON(url, "/api/generate", testKey, `{"model":"chat:latest","stream":false,"prompt":"x"}`); status != 200 {
		t.Error("generate", status)
	}
	if status, _, _ = postJSON(url, "/api/show", testKey, `{"name":"chat:latest"}`); status != 200 {
		t.Error("show", status)
	}
	if status, _, _ = postJSON(url, "/api/pull", testKey, `{"model":"chat:latest","stream":false}`); status != 200 {
		t.Error("pull", status)
	}
	if status, _, _ = postJSON(url, "/api/show", testKey, `{"name":"nope:latest"}`); status != 404 {
		t.Error("unbekannt", status)
	}
	if status, _, _ = postJSON(url, "/api/embed", testKey, `{"model":"local-embedding-gguf:latest","input":"x"}`); status != 200 {
		t.Error("embed", status)
	}
}

func TestOllamaListName(t *testing.T) {
	served := []string{"a", "b", "b:latest", "c:7b"}
	for in, want := range map[string]string{"a": "a:latest", "b": "b", "b:latest": "b:latest", "c:7b": "c:7b"} {
		if got := ollamaListName(in, served); got != want {
			t.Errorf("ollamaListName(%q) = %q, want %q", in, got, want)
		}
	}
}

// An approved open-library model is pulled "successfully" by its Ollama name; an unknown one is refused (403).
func TestOllamaPullHubReference(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"x"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(up.Close)
	hub := node("h", up.URL)
	hub.Model, hub.UpstreamModel = catalog.HubAlias("acme/Tiny-GGUF", "Q4_K_M"), "x"
	g, err := New(cfg(node("a", up.URL), hub), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	status, body, _ := postJSON(s.URL, "/api/pull", testKey, `{"model":"hf.co/acme/Tiny-GGUF:Q4_K_M","stream":false}`)
	if status != 200 || strings.TrimSpace(body) != `{"status":"success"}` {
		t.Error("freigegeben", status, body)
	}
	status, body, _ = postJSON(s.URL, "/api/pull", testKey, `{"model":"hf.co/acme/Other-GGUF:Q4_K_M"}`)
	if status != 403 || !strings.Contains(body, "Modell erst im Dashboard freigeben") {
		t.Error("unbekannt", status, body)
	}
	if status, _, _ := postJSON(s.URL, "/api/pull", testKey, `{"model":"hf.co/../etc:x"}`); status != 404 {
		t.Error("ungültige Referenz", status)
	}
}
