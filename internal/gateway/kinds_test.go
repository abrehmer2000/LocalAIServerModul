package gateway

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"localaiserver/internal/catalog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelKindAndEncodingErrors(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","usage":{"prompt_tokens":1},`+
			`"data":[{"object":"embedding","index":0,"embedding":[0.5,-1.25,3]}]}`)
	}))
	defer up.Close()
	emb := node("e", up.URL)
	emb.Model = catalog.LocalEmbeddingAlias
	g, err := New(cfg(node("a", up.URL), emb), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()
	chatMsg := `"messages":[{"role":"user","content":"x"}]`
	for _, c := range []struct {
		name, path, body, ctype, code, text string
		status                              int
	}{
		{"embeddings auf chat", "/v1/embeddings", `{"model":"chat","input":"x"}`, "application/json",
			"model_not_embedding", "bereit: local-embedding-gguf", 400},
		{"chat auf embedding", "/v1/chat/completions", `{"model":"local-embedding-gguf",` + chatMsg + `}`, "application/json",
			"model_is_embedding", "/v1/embeddings", 400},
		{"completions auf embedding", "/v1/completions", `{"model":"local-embedding-gguf","prompt":"x"}`, "application/json",
			"model_is_embedding", "Embedding-Modell", 400},
		{"embeddings unbekannt", "/v1/embeddings", `{"model":"nope","input":"x"}`, "application/json", "model_not_found", "bereit: ", 404},
		{"415 deutsch", "/v1/embeddings", `{}`, "text/plain", "invalid_content_type", "erforderlich", 415},
	} {
		t.Run(c.name, func(t *testing.T) {
			req, _ := http.NewRequest("POST", s.URL+c.path, strings.NewReader(c.body))
			req.Header.Set("Content-Type", c.ctype)
			req.Header.Set("Authorization", "Bearer "+testKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != c.status || !strings.Contains(string(b), c.code) || !strings.Contains(string(b), c.text) {
				t.Fatalf("got %d %s", resp.StatusCode, b)
			}
		})
	}
	status, body, _ := postJSON(s.URL, "/v1/embeddings", testKey, `{"model":"local-embedding-gguf","input":"x","encoding_format":"base64"}`)
	var out struct {
		Data []struct {
			Embedding string `json:"embedding"`
		} `json:"data"`
	}
	if status != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out.Data) != 1 {
		t.Fatalf("base64 %d %s", status, body)
	}
	raw, err := base64.StdEncoding.DecodeString(out.Data[0].Embedding)
	if err != nil || len(raw) != 12 || math.Float32frombits(binary.LittleEndian.Uint32(raw[4:])) != -1.25 {
		t.Fatalf("decoded %v %v", raw, err)
	}
}
