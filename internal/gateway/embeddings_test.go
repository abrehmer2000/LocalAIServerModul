package gateway

import (
	"io"
	"localaiserver/internal/catalog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// postJSON sends body to path with the test key.
func postJSON(url, path, key, body string) (int, string, error) {
	req, _ := http.NewRequest("POST", url+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

func TestEmbeddingsAndCompletionsEndToEnd(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got[r.URL.Path] = string(b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/embeddings":
			_, _ = io.WriteString(w, `{"model":"engine-model","object":"list","usage":{"prompt_tokens":4,"total_tokens":4},`+
				`"data":[{"embedding":[0.1,0.2,0.3],"index":0,"object":"embedding"}]}`)
		case "/v1/completions":
			_, _ = io.WriteString(w, `{"model":"engine-model","choices":[{"text":"hi"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()
	audit := &memoryAudit{}
	en := node("e", up.URL)
	en.Model = catalog.LocalEmbeddingAlias
	g, err := New(cfg(node("a", up.URL), en), audit)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()

	status, body, err := postJSON(s.URL, "/v1/embeddings", testKey, `{"model":"local-embedding-gguf","input":["SECRET_INPUT"]}`)
	if err != nil || status != 200 || !strings.Contains(body, `"model":"local-embedding-gguf"`) || !strings.Contains(body, "0.3") {
		t.Fatalf("embeddings %d %s %v", status, body, err)
	}
	status, body, err = postJSON(s.URL, "/v1/completions", testKey, `{"model":"chat","prompt":"SECRET_PROMPT","max_tokens":5}`)
	if err != nil || status != 200 || !strings.Contains(body, `"model":"chat"`) || !strings.Contains(body, `"text":"hi"`) {
		t.Fatalf("completions %d %s %v", status, body, err)
	}
	mu.Lock()
	if !strings.Contains(got["/v1/embeddings"], `"model":"engine-model"`) || !strings.Contains(got["/v1/completions"], `"max_tokens":5`) {
		t.Fatalf("upstream bodies %v", got)
	}
	mu.Unlock()
	audit.mu.Lock()
	defer audit.mu.Unlock()
	var completed int
	for _, e := range audit.events {
		if strings.Contains(e.Outcome+e.Type+e.IgnoredFields, "SECRET") {
			t.Fatalf("content in audit: %+v", e)
		}
		if e.Type == "inference.completed" {
			completed++
			if e.PromptTokens == nil || (e.NodeID != "a" && e.NodeID != "e") || e.Revision != "test-revision" {
				t.Fatalf("incomplete audit %+v", e)
			}
		}
	}
	if completed != 2 {
		t.Fatalf("completed events: %d", completed)
	}
}

func TestEmbeddingsAndCompletionsValidation(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("upstream must not be called") }))
	defer up.Close()
	g, err := New(cfg(node("a", up.URL)), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()
	tests := []struct {
		name, path, key, body string
		status                int
		want                  string
	}{
		{"no key", "/v1/embeddings", "", `{"model":"local-embedding-gguf","input":"x"}`, 401, "invalid_api_key"},
		{"empty input", "/v1/embeddings", testKey, `{"model":"chat","input":""}`, 400, `"param":"input"`},
		{"missing model", "/v1/embeddings", testKey, `{"input":"x"}`, 400, `"param":"model"`},
		{"unknown model", "/v1/embeddings", testKey, `{"model":"nope","input":"x"}`, 404, "model_not_found"},
		{"bad format", "/v1/embeddings", testKey, `{"model":"chat","input":"x","encoding_format":"hex"}`, 400, `"param":"encoding_format"`},
		{"unknown field", "/v1/embeddings", testKey, `{"model":"chat","input":"x","dimensions":2}`, 400, `"param":"dimensions"`},
		{"too large", "/v1/embeddings", testKey, `{"model":"chat","input":"` + strings.Repeat("x", 5000) + `"}`, 413, "invalid_request"},
		{"prompt missing", "/v1/completions", testKey, `{"model":"chat"}`, 400, `"param":"prompt"`},
		{"bad max_tokens", "/v1/completions", testKey, `{"model":"chat","prompt":"x","max_tokens":100000}`, 400, `"param":"max_tokens"`},
		{"n=2", "/v1/completions", testKey, `{"model":"chat","prompt":"x","n":2}`, 400, `"param":"n"`},
		{"bad temperature", "/v1/completions", testKey, `{"model":"chat","prompt":"x","temperature":9}`, 400, `"param":"temperature"`},
		{"unknown model", "/v1/completions", testKey, `{"model":"nope","prompt":"x"}`, 404, "model_not_found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, body, err := postJSON(s.URL, tc.path, tc.key, tc.body)
			if err != nil || status != tc.status || !strings.Contains(body, tc.want) {
				t.Fatalf("%d %s %v", status, body, err)
			}
		})
	}
}

func TestEmbeddingFlagMakesAliasEmbedding(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"model":"engine-model","object":"list","usage":{"prompt_tokens":1,"total_tokens":1},`+
			`"data":[{"embedding":[0.1],"index":0,"object":"embedding"}]}`)
	}))
	defer up.Close()
	en := node("e", up.URL)
	en.Model = "my-embedder"
	en.Embedding = true
	g, err := New(cfg(node("a", up.URL), en), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()
	if status, body, err := postJSON(s.URL, "/v1/embeddings", testKey, `{"model":"my-embedder","input":"x"}`); err != nil || status != 200 {
		t.Fatalf("embeddings %d %s %v", status, body, err)
	}
	status, body, _ := postJSON(s.URL, "/v1/embeddings", testKey, `{"model":"chat","input":"x"}`)
	if status != 400 || !strings.Contains(body, "model_not_embedding") {
		t.Fatalf("chat on embeddings %d %s", status, body)
	}
	status, body, _ = postJSON(s.URL, "/v1/chat/completions", testKey, `{"model":"my-embedder","messages":[{"role":"user","content":"x"}]}`)
	if status != 400 || !strings.Contains(body, "model_is_embedding") {
		t.Fatalf("embedder on chat %d %s", status, body)
	}
}
