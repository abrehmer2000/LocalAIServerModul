package gateway

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"localaiserver/internal/management"
	"localaiserver/internal/pool"
)

func TestKeepAliveSeconds(t *testing.T) {
	maxKA := management.MaxKeepAliveSeconds
	for raw, want := range map[string]int{
		`"10m"`: 600, `"30s"`: 30, `"1h"`: 3600, `"2h"`: maxKA, `"1.5s"`: 2, `"90"`: 90, `300`: 300, `7200`: maxKA,
		`-1`: maxKA, `"-1"`: maxKA, `"-5m"`: maxKA, `0`: -1, `"0"`: -1, `"0s"`: -1, `""`: 0, `"soon"`: 0, `null`: 0, `true`: 0, `[1]`: 0, `{}`: 0,
		``: 0, `"1e999"`: 0,
	} {
		if got := keepAliveSeconds(json.RawMessage(raw)); got != want {
			t.Errorf("keep_alive %s = %d, want %d", raw, got, want)
		}
	}
}

// keepAliveGateway has one agent node in on-demand standby; upstream collects the keep-alive header each request carried.
func keepAliveGateway(t *testing.T) (string, *Gateway, *atomic.Value) {
	t.Helper()
	seen := &atomic.Value{}
	seen.Store("")
	url, g := visionGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get(management.KeepAliveHeader))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`))
	}))
	return url, g, seen
}

func TestKeepAliveHeaderOnlyFromValidatedBody(t *testing.T) {
	url, _, seen := keepAliveGateway(t)
	do := func(path, body string, hdr ...string) string {
		t.Helper()
		seen.Store("")
		req, _ := http.NewRequest("POST", url+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(path, resp.StatusCode)
		}
		return seen.Load().(string)
	}
	if got := do("/api/generate", `{"model":"chat","prompt":"x","stream":false,"keep_alive":"1m"}`); got != "60" {
		t.Errorf("keep_alive 1m: header %q", got)
	}
	if got := do("/api/chat", `{"model":"chat","messages":[{"role":"user","content":"x"}],"stream":false,"keep_alive":-1}`); got != "3600" {
		t.Errorf("keep_alive -1: header %q", got)
	}
	if got := do("/api/generate", `{"model":"chat","prompt":"x","stream":false,"keep_alive":0}`); got != "-1" {
		t.Errorf("keep_alive 0 must ask for unload: header %q", got)
	}
	if got := do("/api/generate", `{"model":"chat","prompt":"x","stream":false,"keep_alive":"soon"}`); got != "" {
		t.Errorf("invalid keep_alive must be ignored: header %q", got)
	}
	// A client must not set the header itself, neither on the Ollama nor on the OpenAI endpoints.
	if got := do("/api/generate", `{"model":"chat","prompt":"x","stream":false}`, management.KeepAliveHeader, "999"); got != "" {
		t.Errorf("client header on /api/generate reached the node: %q", got)
	}
	body := `{"model":"chat","messages":[{"role":"user","content":"x"}]}`
	if got := do("/v1/chat/completions", body, management.KeepAliveHeader, "999"); got != "" {
		t.Errorf("client header on /v1 reached the node: %q", got)
	}
}

func TestOllamaPsShowsOnlyRunningEngines(t *testing.T) {
	url, g, _ := keepAliveGateway(t)
	get := func(path string) string {
		t.Helper()
		status, body := ollamaGet(t, url, path, testKey)
		if status != 200 {
			t.Fatal(path, status, body)
		}
		return body
	}
	g.pool.SetEngine("v", pool.Engine{}) // standby
	if ps := get("/api/ps"); strings.Contains(ps, `"chat:latest"`) {
		t.Errorf("standby model in /api/ps: %s", ps)
	}
	if tags := get("/api/tags"); !strings.Contains(tags, `"chat:latest"`) {
		t.Errorf("standby model missing in /api/tags: %s", tags)
	}
	unload := time.Now().Add(time.Minute).Unix()
	g.pool.SetEngine("v", pool.Engine{Running: true, Size: 4000, SizeVRAM: 1000, UnloadAt: unload})
	var ps struct {
		Models []struct {
			Name      string `json:"name"`
			Size      int64  `json:"size"`
			SizeVRAM  int64  `json:"size_vram"`
			ExpiresAt string `json:"expires_at"`
		} `json:"models"`
	}
	if err := json.Unmarshal([]byte(get("/api/ps")), &ps); err != nil || len(ps.Models) != 2 { // plus the static node
		t.Fatal(err, ps)
	}
	m := ps.Models[1]
	want := time.Unix(unload, 0).UTC().Format(time.RFC3339)
	if m.Name != "chat:latest" || m.Size != 4000 || m.SizeVRAM != 1000 || m.ExpiresAt != want {
		t.Errorf("%+v, want expires_at %s", m, want)
	}
}

func TestOllamaPsLongRunningEngineExpiresFarAway(t *testing.T) {
	url, g, _ := keepAliveGateway(t)
	g.pool.SetEngine("v", pool.Engine{Running: true, Size: 10})
	if _, body := ollamaGet(t, url, "/api/ps", testKey); !strings.Contains(body, `"expires_at":"2099`) {
		t.Error(body)
	}
}

// An empty generate/chat request only loads or unloads: the agent's load endpoint is called and no inference runs.
func TestOllamaEmptyRequestLoadsOrUnloads(t *testing.T) {
	var path, header atomic.Value
	url, g := visionGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.URL.Path)
		header.Store(r.Header.Get(management.KeepAliveHeader))
		_, _ = w.Write([]byte("{}"))
	}))
	clock := time.Now()
	g.now = func() time.Time { return clock }
	for _, c := range []struct{ api, body, reason, keep string }{
		{"/api/generate", `{"model":"chat","keep_alive":"10m"}`, "load", "600"},
		{"/api/chat", `{"model":"chat:latest","messages":[]}`, "load", ""},
		{"/api/generate", `{"model":"chat","prompt":"","keep_alive":0}`, "unload", "-1"},
		{"/api/chat", `{"model":"chat","keep_alive":"0s"}`, "unload", "-1"},
	} {
		path.Store("")
		clock = clock.Add(time.Minute) // keep_alive 0 is limited per key and model
		status, out := post(t, url, c.api, c.body)
		var v map[string]any
		_ = json.Unmarshal([]byte(out), &v)
		if status != 200 || v["done"] != true || v["done_reason"] != c.reason || path.Load() != management.LoadPath ||
			header.Load() != c.keep {
			t.Errorf("%s %s: %d %s (upstream %v, header %v)", c.api, c.body, status, out, path.Load(), header.Load())
		}
		if strings.Contains(c.api, "chat") {
			if m, _ := v["message"].(map[string]any); m["role"] != "assistant" || m["content"] != "" {
				t.Errorf("%s: message %v", c.api, v["message"])
			}
		} else if v["response"] != "" {
			t.Errorf("%s: response %v", c.api, v["response"])
		}
		if v["model"] == "" || v["created_at"] == "" {
			t.Errorf("%s: %s", c.api, out)
		}
		// A real request right after a load must still reach the inference endpoint.
		real := `{"model":"chat","messages":[{"role":"user","content":"hi"}],"stream":false}`
		if strings.Contains(c.api, "generate") {
			real = `{"model":"chat","prompt":"hi","stream":false}`
		}
		post(t, url, c.api, real)
		if path.Load() != "/v1/chat/completions" {
			t.Errorf("%s after a load: upstream %v", c.api, path.Load())
		}
	}
}

// A static node has no engine to load: the request is answered without reaching it.
func TestOllamaEmptyRequestOnStaticNode(t *testing.T) {
	var hits atomic.Int32
	url, _ := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	status, out := post(t, url, "/api/generate", `{"model":"chat"}`)
	if status != 200 || !strings.Contains(out, `"done":true`) || !strings.Contains(out, `"done_reason":"load"`) || hits.Load() != 0 {
		t.Errorf("%d %s hits=%d", status, out, hits.Load())
	}
}
