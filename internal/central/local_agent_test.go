package central

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/store"
)

const testAgentToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeAgent mimics the token-protected setup API of the agent.
type fakeAgent struct {
	mu        sync.Mutex
	dir       string
	connected bool
	bundle    map[string]any
	embedding map[string]any
	removed   bool
}

func (f *fakeAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-Setup-Token") != testAgentToken {
		http.Error(w, "setup token required", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/setup/status":
		_ = json.NewEncoder(w).Encode(map[string]any{"connected": f.connected, "data_directory": f.dir})
	case "/setup/connect":
		var in struct {
			Bundle map[string]any `json:"bundle"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.bundle, f.connected = in.Bundle, true
		w.WriteHeader(http.StatusCreated)
	case "/setup/embedding":
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.embedding = in
		w.WriteHeader(http.StatusCreated)
	case "/setup/embedding/disconnect":
		f.removed = true
		_, _ = io.WriteString(w, `{"disconnected":true,"node_id":"this-pc-embedding"}`)
	default:
		http.NotFound(w, r)
	}
}

func publishAgent(t *testing.T, dir string) *fakeAgent {
	t.Helper()
	agent := &fakeAgent{dir: dir}
	srv := httptest.NewServer(agent)
	t.Cleanup(srv.Close)
	raw, _ := json.Marshal(map[string]string{"url": srv.URL, "token": testAgentToken})
	if err := os.WriteFile(filepath.Join(dir, agentSessionFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestLocalAgentRejectsNonLoopbackPeer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, remote, forwarded string }{
		{"lan peer", "192.0.2.7:4000", ""},
		{"forwarded", "127.0.0.1:4000", "192.0.2.7"},
		{"garbage", "not-an-address", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, "/admin/local-agent", nil)
			req.RemoteAddr = tc.remote
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			rec := httptest.NewRecorder()
			if requireLoopbackPeer(rec, req) || rec.Code != http.StatusForbidden {
				t.Fatalf("accepted %s: %d", tc.name, rec.Code)
			}
		})
	}
}

func TestLocalAgentEnrollmentIsSingleUseAndAudited(t *testing.T) {
	agentDir := t.TempDir()
	t.Setenv(agentDirEnv, agentDir)
	dir := t.TempDir()
	api, ui := freePort(t), freePort(t)
	ready := make(chan [2]string, 1)
	stop, done := startRun(t, Options{Dir: dir, APIPort: api, UIPort: ui, UI: true, OnReady: func(u, k string) { ready <- [2]string{u, k} }})
	var uiURL, key string
	select {
	case r := <-ready:
		uiURL, key = r[0], r[1]
	case err := <-done:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		t.Fatal("not ready")
	}
	var postBody func(path, body string) (int, string)
	body := `{"id":"this-pc","gateway":"https://127.0.0.1:` + strconv.Itoa(api) + `"}`
	post := func(path string) (int, string) { return postBody(path, body) }
	postBody = func(path, body string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, uiURL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(res.Body)
		return res.StatusCode, b.String()
	}
	waitFor(t, "ui", func() bool { return statusOK(http.DefaultClient, uiURL+"/") })
	if code, text := post("/admin/local-agent"); code != http.StatusConflict || !strings.Contains(text, "local_agent_unavailable") {
		t.Fatalf("without agent: %d %s", code, text)
	}
	agent := publishAgent(t, agentDir)
	if code, text := post("/admin/local-agent"); code != http.StatusCreated || !strings.Contains(text, "this-pc") {
		t.Fatalf("enroll: %d %s", code, text)
	}
	agent.mu.Lock()
	token, _ := agent.bundle["token"].(string)
	agent.mu.Unlock()
	if !strings.HasPrefix(token, "jt_") {
		t.Fatalf("agent got no join token: %v", agent.bundle)
	}
	if code, text := post("/admin/local-agent"); code != http.StatusConflict || !strings.Contains(text, "already_connected") {
		t.Fatalf("reuse: %d %s", code, text)
	}
	embed := `{"id":"this-pc-embedding","gateway":"https://127.0.0.1:` + strconv.Itoa(api) + `","model":"/models/embed.gguf"}`
	if code, text := postBody("/admin/local-agent/embedding", `{"id":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("embedding without file: %d %s", code, text)
	}
	code, text := postBody("/admin/local-agent/embedding", embed)
	if code != http.StatusCreated || !strings.Contains(text, "this-pc-embedding") {
		t.Fatalf("embedding: %d %s", code, text)
	}
	agent.mu.Lock()
	gotModel, _ := agent.embedding["model"].(string)
	agent.mu.Unlock()
	if gotModel != "/models/embed.gguf" {
		t.Fatalf("agent got embedding model %q", gotModel)
	}
	if code, text := postBody("/admin/local-agent/embedding/disconnect", "{}"); code != http.StatusOK {
		t.Fatalf("embedding disconnect: %d %s", code, text)
	}
	agent.mu.Lock()
	removed := agent.removed
	agent.mu.Unlock()
	if !removed {
		t.Fatal("agent was not asked to drop the embedding node")
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, filepath.Join(dir, "gateway.db"), "admin.local_agent_enrollment"); n != 2 { // chat node and embedding companion
		t.Fatalf("enrollment audit events: %d", n)
	}
}

func TestRevokeCompanionOnlyTouchesEmbeddingNode(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	join := func(id, model string) {
		n := config.Node{ID: id, Model: model, Revision: "r", Capacity: 1}
		if err := st.IssueJoin(ctx, "h-"+id, n, time.Now().Add(time.Hour), "test"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Join(ctx, "h-"+id, func(config.Node) (string, string, error) { return "cert", "fp-" + id, nil }); err != nil {
			t.Fatal(err)
		}
	}
	join("this-pc", "chat-model")
	c := &central{store: st}
	r := httptest.NewRequest(http.MethodPost, "/admin/local-agent/embedding/disconnect", nil)
	if revoked, code := c.revokeCompanion(r, "this-pc"); revoked || code != "local_agent_node_not_companion" {
		t.Fatalf("chat node: revoked=%v code=%q", revoked, code)
	}
	if revoked, code := c.revokeCompanion(r, "unknown"); revoked || code != "" {
		t.Fatalf("unknown node: revoked=%v code=%q", revoked, code)
	}
	st.Close()
	if revoked, code := c.revokeCompanion(r, "this-pc"); revoked || code != "local_agent_revoke_not_done" {
		t.Fatalf("store error: revoked=%v code=%q", revoked, code)
	}
}
