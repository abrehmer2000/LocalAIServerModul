package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// fakeCentral lays out a data directory like quickstart does, with key as
// the valid administrator key.
func fakeCentral(t *testing.T, key string) Central {
	c := Central{Dir: t.TempDir(), UIPort: 3000, GatewayPort: 8443}
	writeJSON(t, filepath.Join(c.Dir, "config.json"), map[string]any{"keys": []map[string]any{{"id": "local-preview", "admin": true, "sha256": hash(key)}}})
	writeJSON(t, filepath.Join(c.Dir, "access.json"), map[string]string{"key": key})
	return c
}

func TestLoginKeyIgnoresRotatedKeys(t *testing.T) {
	c := fakeCentral(t, "kb_current")
	writeJSON(t, filepath.Join(c.Dir, "admin-access.json"), map[string]string{"key": "kb_rotated_away"})
	key, err := c.LoginKey()
	if err != nil || key != "kb_current" {
		t.Fatalf("key %q, %v", key, err)
	}
	writeJSON(t, filepath.Join(c.Dir, "access.json"), map[string]string{"key": "kb_revoked"})
	if _, err := c.LoginKey(); err == nil {
		t.Fatal("a key that config.json no longer lists was accepted")
	}
}

func TestLoginURLMatchesQuickstartFormat(t *testing.T) {
	c := fakeCentral(t, "kb_secret")
	u, err := c.LoginURL()
	if err != nil {
		t.Fatal(err)
	}
	prefix := "http://127.0.0.1:3000/#access="
	if !strings.HasPrefix(u, prefix) {
		t.Fatalf("url %s", u)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(u, prefix))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"key":"kb_secret","user":"local-preview"}` {
		t.Fatalf("login payload %s", raw)
	}
}

func TestCommandLines(t *testing.T) {
	c := Central{Dir: "/data/Zentrale", UIPort: 3001, GatewayPort: 8444}
	if got := strings.Join(c.Args(), " "); got != "quickstart --dir /data/Zentrale --port 3001 --gateway-port 8444" {
		t.Errorf("central args %s", got)
	}
	a := Agent{Dir: "/data/agent"}
	if got := strings.Join(a.Args(), " "); got != "agent-ui --dir /data/agent --open-browser=false --quiet-setup" {
		t.Errorf("agent args %s", got)
	}
	if got := strings.Join(a.BootstrapArgs("/tmp/c.json"), " "); got != "agent-bootstrap --dir /data/agent --bundle /tmp/c.json" {
		t.Errorf("bootstrap args %s", got)
	}
}

// adminServer serves the admin API over TLS and records requests; the
// Central's CA file holds the server's certificate.
func adminServer(t *testing.T, key string, handler http.HandlerFunc) Central {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	c := fakeCentral(t, key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.MkdirAll(filepath.Join(c.Dir, "pki"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.caFile(), certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	c.GatewayPort, _ = strconv.Atoi(port)
	return c
}

func TestEnrollSendsAdminRequest(t *testing.T) {
	var got struct {
		auth, user string
		body       map[string]string
	}
	c := adminServer(t, "kb_admin", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/admin/enroll" {
			http.NotFound(w, r)
			return
		}
		got.auth, got.user = r.Header.Get("Authorization"), r.Header.Get("X-User-ID")
		json.NewDecoder(r.Body).Decode(&got.body)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"token":"jt_x"}`)
	})
	admin, err := NewAdmin(c)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := admin.Enroll(context.Background(), "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if string(bundle) != `{"token":"jt_x"}` || got.auth != "Bearer kb_admin" || got.user != adminUser {
		t.Fatalf("bundle %s, request %+v", bundle, got)
	}
	if got.body["id"] != "laptop" || got.body["gateway"] != c.GatewayURL() {
		t.Fatalf("body %v", got.body)
	}
}

func TestNodeConnectedNeedsAReport(t *testing.T) {
	overview := `{"devices":[
		{"id":"silent","report":{"os":""}},
		{"id":"revoked","revoked":true,"report":{"os":"linux"}},
		{"id":"laptop","report":{"os":"darwin"}}]}`
	c := adminServer(t, "kb_admin", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, overview) })
	admin, err := NewAdmin(c)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"laptop": true, "silent": false, "revoked": false, "missing": false} {
		got, err := admin.NodeConnected(context.Background(), id)
		if err != nil || got != want {
			t.Errorf("%s: connected=%t (%v), want %t", id, got, err, want)
		}
	}
	if err := admin.Reachable(context.Background()); err != nil {
		t.Errorf("Reachable: %v", err)
	}
}

func TestAdminReportsRejections(t *testing.T) {
	status := http.StatusConflict
	c := adminServer(t, "kb_admin", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"some_code"}`, status)
	})
	admin, _ := NewAdmin(c)
	if _, err := admin.Enroll(context.Background(), "laptop"); !errors.Is(err, ErrNodeExists) || !strings.Contains(err.Error(), "some_code") {
		t.Fatalf("conflict: %v", err)
	}
	status = http.StatusForbidden
	if _, err := admin.Enroll(context.Background(), "laptop"); err == nil || errors.Is(err, ErrNodeExists) {
		t.Fatalf("forbidden: %v", err)
	}
}

func TestConfiguredGatewayPort(t *testing.T) {
	c := Central{Dir: t.TempDir()}
	writeJSON(t, filepath.Join(c.Dir, "config.json"), map[string]string{"listen": "127.0.0.1:8555"})
	if port, err := c.ConfiguredGatewayPort(); err != nil || port != 8555 {
		t.Fatalf("port %d, %v", port, err)
	}
}

func TestStopUIUsesTheSessionToken(t *testing.T) {
	var token string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/setup/quit" && r.Method == http.MethodPost {
			token = r.Header.Get("X-Setup-Token")
		}
	}))
	defer server.Close()
	a := Agent{Dir: t.TempDir()}
	if err := a.StopUI(context.Background()); err != nil {
		t.Fatalf("no session file: %v", err)
	}
	writeJSON(t, filepath.Join(a.Dir, ".ui-session.json"), map[string]string{"url": server.URL, "token": "abc"})
	if err := a.StopUI(context.Background()); err != nil || token != "abc" {
		t.Fatalf("token %q, %v", token, err)
	}
	if running, err := a.UIRunning(context.Background()); err != nil || !running {
		t.Fatalf("running %t, %v", running, err)
	}
	if link, err := a.UILink(); err != nil || link != server.URL+"/#abc" {
		t.Fatalf("link %q, %v", link, err)
	}
	server.Close()
	if running, err := a.UIRunning(context.Background()); err != nil || running {
		t.Fatalf("after close: running %t, %v", running, err)
	}
	writeJSON(t, filepath.Join(a.Dir, ".ui-session.json"), map[string]string{"url": "http://example.com", "token": "abc"})
	if err := a.StopUI(context.Background()); err == nil {
		t.Fatal("non-local session URL accepted")
	}
}

func TestNodeID(t *testing.T) {
	cases := map[string]string{
		"Adas-MacBook-Pro.local": "adas-macbook-pro.local",
		"DESKTOP-ÄÖÜ 42":         "desktop-42",
		"---":                    "dieser-rechner",
		"":                       "dieser-rechner",
		strings.Repeat("a", 80):  strings.Repeat("a", 63),
	}
	for host, want := range cases {
		if got := NodeID(host); got != want {
			t.Errorf("NodeID(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestAgentEnrollmentReadsOnlyTheIdentity(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	if a.Enrolled() {
		t.Fatal("enrolled without agent.json")
	}
	writeJSON(t, filepath.Join(a.Dir, "agent.json"), map[string]any{
		"gateway": "https://127.0.0.1:8443", "private_key": "secret",
		"identity": map[string]any{"node": map[string]string{"id": "laptop"}},
	})
	e, err := a.Enrollment()
	if err != nil || e.NodeID != "laptop" || e.Gateway != "https://127.0.0.1:8443" || !a.Enrolled() {
		t.Fatalf("enrollment %+v, %v", e, err)
	}
}

func TestModelsDirFollowsAgentSettings(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	if got := a.ModelsDir(); got != filepath.Join(a.Dir, "models") {
		t.Errorf("default %s", got)
	}
	elsewhere := filepath.Join(t.TempDir(), "big-disk")
	writeJSON(t, filepath.Join(a.Dir, "settings.json"), map[string]string{"models": elsewhere})
	if got := a.ModelsDir(); got != elsewhere {
		t.Errorf("configured %s, want %s", got, elsewhere)
	}
}
