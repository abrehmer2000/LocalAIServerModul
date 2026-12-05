package gateway

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// startRealEngine runs llama-server on a free loopback port and returns its base URL once /health is ok.
func startRealEngine(t *testing.T, bin, model string, p engine.Profile) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, engine.Args(p, model, "engine-model", "127.0.0.1", port)...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	base := "http://127.0.0.1:" + port
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(base + "/health"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return base
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("engine not ready")
	return ""
}

// TestRealEngineCompletionsAndEmbeddings runs both endpoints through the gateway against a real llama-server.
// Skipped unless KIB_REAL_ENGINE (binary) and KIB_REAL_MODEL (small GGUF) are set.
func TestRealEngineCompletionsAndEmbeddings(t *testing.T) {
	bin, model := os.Getenv("KIB_REAL_ENGINE"), os.Getenv("KIB_REAL_MODEL")
	if bin == "" || model == "" {
		t.Skip("KIB_REAL_ENGINE / KIB_REAL_MODEL not set")
	}
	chatURL := startRealEngine(t, bin, model, engine.Profile{CtxPerSlot: 2048, GPU: "cpu", KVCacheType: "f16"})
	ep := engine.Profile{CtxPerSlot: 2048, GPU: "cpu", KVCacheType: "f16", Embedding: true, Pooling: "mean"}
	embURL := startRealEngine(t, bin, model, ep)
	emb := node("emb", embURL)
	emb.Model = catalog.LocalEmbeddingAlias
	g, err := New(cfg(node("txt", chatURL), emb), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()

	req := `{"model":"chat","prompt":"Once upon a time","max_tokens":8,"temperature":0}`
	status, body, err := postJSON(s.URL, "/v1/completions", testKey, req)
	var comp struct {
		Model   string `json:"model"`
		Choices []struct {
			Text string `json:"text"`
		} `json:"choices"`
	}
	if err != nil || status != 200 || json.Unmarshal([]byte(body), &comp) != nil || len(comp.Choices) == 0 || comp.Choices[0].Text == "" {
		t.Fatalf("completions %d %s %v", status, body, err)
	}
	t.Logf("completion model=%s text=%q", comp.Model, comp.Choices[0].Text)

	status, body, err = postJSON(s.URL, "/v1/completions", testKey, `{"model":"chat","prompt":"Once","max_tokens":4,"stream":true}`)
	if err != nil || status != 200 || !strings.Contains(body, "data: [DONE]") || !strings.Contains(body, `"model":"chat"`) {
		t.Fatalf("streaming completions %d %.300s %v", status, body, err)
	}

	status, body, err = postJSON(s.URL, "/v1/embeddings", testKey, `{"model":"local-embedding-gguf","input":["hello world","second text"]}`)
	var out struct {
		Model string `json:"model"`
		Data  []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err != nil || status != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out.Data) != 2 || len(out.Data[0].Embedding) == 0 {
		t.Fatalf("embeddings %d %.200s %v", status, body, err)
	}
	if out.Model != catalog.LocalEmbeddingAlias || strings.Contains(body, "engine-model") {
		t.Fatalf("model not rewritten: %.200s", body)
	}
	t.Logf("embedding dims=%d inputs=%d", len(out.Data[0].Embedding), len(out.Data))
	checkRealBase64(t, s.URL, out.Data[0].Embedding)
}

// checkRealBase64 asks for base64 output and expects the same values as the float answer, at float32 precision.
func checkRealBase64(t *testing.T, url string, want []float64) {
	status, body, err := postJSON(url, "/v1/embeddings", testKey, `{"model":"local-embedding-gguf","input":["hello world","second text"],`+
		`"encoding_format":"base64"}`)
	var out struct {
		Data []struct {
			Embedding string `json:"embedding"`
		} `json:"data"`
	}
	if err != nil || status != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out.Data) != 2 {
		t.Fatalf("base64 embeddings %d %.200s %v", status, body, err)
	}
	raw, err := base64.StdEncoding.DecodeString(out.Data[0].Embedding)
	if err != nil || len(raw) != 4*len(want) {
		t.Fatalf("base64 length %d for %d dims: %v", len(raw), len(want), err)
	}
	for i, w := range want {
		if got := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))); math.Abs(got-w) > 1e-6*(1+math.Abs(w)) {
			t.Fatalf("dim %d: base64 %v vs float %v", i, got, w)
		}
	}
}
