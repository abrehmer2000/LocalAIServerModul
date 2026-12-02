package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"localaiserver/internal/config"
	"localaiserver/internal/management"
	"localaiserver/internal/tunnel"
)

func TestNewEngineKeyIsRandomHex(t *testing.T) {
	a, b := newEngineKey(), newEngineKey()
	if len(a) != 64 || a == b || strings.Trim(a, "0123456789abcdef") != "" {
		t.Fatalf("keys %q %q", a, b)
	}
}

// The runner must replace the client's Authorization by the engine key on proxied requests, tunnel tasks
// and health probes, and the key must not appear in the report.
func TestEngineKeyOnUpstreamRequests(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		if r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[{"id":"m"}]}`))
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	r := &Runner{state: State{Identity: management.Identity{Node: config.Node{UpstreamModel: "m"}}}, upstream: u, transport: &http.Transport{}}
	r.keys.set(u.Host, "secretkey")

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer client-token")
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, req)
	if !r.Ready(context.Background()) {
		t.Fatal("not ready with key")
	}
	resp, err := r.forwardTask(
		context.Background(),
		tunnel.Task{ID: strings.Repeat("a", 32), Path: "/v1/chat/completions", Body: []byte(`{}`)},
	)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	for _, p := range []string{"/v1/chat/completions", "/health", "/v1/models"} {
		if got[p] != "Bearer secretkey" {
			t.Errorf("%s sent Authorization %q", p, got[p])
		}
	}
	b, _ := json.Marshal(management.Report{State: management.StateRunning})
	if strings.Contains(string(b), "secretkey") {
		t.Fatal("key in report")
	}
}

func TestFetchPropsSendsKey(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Write([]byte(`{"total_slots":2,"default_generation_settings":{"n_ctx":8192},"build_info":"b1"}`))
	}))
	defer srv.Close()
	if _, _, _, err := fetchProps(context.Background(), srv.Client(), srv.URL, "k1"); err != nil || auth != "Bearer k1" {
		t.Fatalf("auth %q err %v", auth, err)
	}
	if _, _, _, err := fetchProps(context.Background(), srv.Client(), srv.URL, ""); err != nil || auth != "" {
		t.Fatalf("auth %q err %v", auth, err)
	}
}
