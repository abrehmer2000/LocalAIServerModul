package central

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"localaiserver/internal/store"
)

func (f *netFixture) admin(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	url := "https://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(f.api)) + path
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.key)
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// ollamaGet calls the plain-HTTP Ollama listener without any key header.
func (f *netFixture) ollamaGet(t *testing.T, path string) int {
	t.Helper()
	resp, err := http.Get("http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(f.ollama)) + path)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func (f *netFixture) ollamaListening() bool {
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.ollama)))
	if err == nil {
		conn.Close()
	}
	return err == nil
}

func (f *netFixture) setOllama(t *testing.T, cidrs, keyID string) int {
	t.Helper()
	status, _ := f.admin(t, "POST", "/admin/settings/ollama", fmt.Sprintf(`{"enabled":true,"cidrs":[%s],"key_id":%q}`, cidrs, keyID))
	return status
}

func (f *netFixture) newKey(t *testing.T, admin bool) string {
	t.Helper()
	status, out := f.admin(t, "POST", "/admin/keys", fmt.Sprintf(`{"owner":"team-a","admin":%v}`, admin))
	id, _ := out["id"].(string)
	if status != 201 || id == "" {
		t.Fatalf("create key: %d %v", status, out)
	}
	return id
}

func (f *netFixture) waitAPI(t *testing.T) {
	t.Helper()
	waitFor(t, "api", func() bool { return statusOK(f.client, "https://127.0.0.1:"+strconv.Itoa(f.api)+"/healthz") })
}

func TestOllamaAccessIsOffByDefaultAndValidated(t *testing.T) {
	f := startManaged(t)
	f.waitAPI(t)
	if f.ollamaListening() {
		t.Fatal("listener must not exist unless enabled")
	}
	id, adminID := f.newKey(t, false), f.newKey(t, true)
	for name, status := range map[string]int{
		"no networks":   f.setOllama(t, ``, id),
		"everyone":      f.setOllama(t, `"0.0.0.0/0"`, id),
		"not a network": f.setOllama(t, `"lan"`, id),
		"unknown key":   f.setOllama(t, `"127.0.0.0/8"`, "key-nope"),
		"admin key":     f.setOllama(t, `"127.0.0.0/8"`, adminID),
	} {
		if status != 400 {
			t.Errorf("%s: status %d, want 400", name, status)
		}
	}
	if f.ollamaListening() {
		t.Fatal("rejected settings must not open the port")
	}
}

func TestOllamaAccessActsAsChosenKeyOnOllamaPathsOnly(t *testing.T) {
	f := startManaged(t)
	f.waitAPI(t)
	id := f.newKey(t, false)
	if status := f.setOllama(t, `"127.0.0.0/8"`, id); status != 200 {
		t.Fatalf("enable: %d", status)
	}
	if got := f.ollamaGet(t, "/api/tags"); got != 200 {
		t.Fatalf("/api/tags: %d", got)
	}
	if got := f.ollamaGet(t, "/"); got != 200 {
		t.Fatalf("/: %d", got)
	}
	for _, path := range []string{"/v1/models", "/admin/settings/ollama", "/internal/x", "/healthz", "/app.js"} {
		if got := f.ollamaGet(t, path); got != 404 {
			t.Errorf("%s: %d, want 404", path, got)
		}
	}
	if !auditHasKey(t, filepath.Join(f.dir, "gateway.db"), "models.listed", id) {
		t.Fatal("request not attributed to the chosen key in the audit log")
	}
	// A key sent by the client must not be used: it would travel unencrypted.
	other := f.newKey(t, false)
	_, out := f.admin(t, "POST", "/admin/keys", `{"owner":"team-b"}`)
	secret, _ := out["key"].(string)
	req, _ := http.NewRequest("GET", "http://127.0.0.1:"+strconv.Itoa(f.ollama)+"/api/tags", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("X-User-ID", "spoofed")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || secret == "" {
		t.Fatalf("client key request: %d (secret %q)", resp.StatusCode, secret)
	}
	db := filepath.Join(f.dir, "gateway.db")
	if auditHasKey(t, db, "models.listed", other) || !auditHasSubUser(t, db, "ip:127.0.0.1") || auditHasSubUser(t, db, "spoofed") {
		t.Fatal("audit must show the fixed key and the client IP, not the client's key or X-User-ID")
	}
}

func TestOllamaAccessReportsBusyPortAndRejectsMappedCIDR(t *testing.T) {
	f := startManaged(t)
	f.waitAPI(t)
	id := f.newKey(t, false)
	if status := f.setOllama(t, `"::ffff:10.0.0.0/104"`, id); status != 400 {
		t.Fatalf("mapped CIDR: %d, want 400", status)
	}
	if status := f.setOllama(t, `"127.0.0.0/8"`, id); status != 200 {
		t.Fatalf("enable: %d", status)
	}
	if _, v := f.admin(t, "GET", "/admin/settings/ollama", ""); v["running"] != true {
		t.Fatalf("running state: %v", v)
	}
	f.stop()
	<-f.done
	busy, err := net.Listen("tcp", net.JoinHostPort("0.0.0.0", strconv.Itoa(f.ollama)))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	ready := make(chan string, 1)
	startRun(t, Options{
		Dir: f.dir, APIPort: f.api, UIPort: freePort(t), UI: true, OllamaPort: f.ollama,
		OnReady: func(u, _ string) { ready <- u },
	})
	<-ready
	_, v := f.admin(t, "GET", "/admin/settings/ollama", "")
	if v["enabled"] != true || v["running"] != false || v["error"] != "port_in_use" {
		t.Fatalf("busy port state: %v", v)
	}
}

func TestOllamaAccessRejectsOtherNetworksAndRevokedKey(t *testing.T) {
	f := startManaged(t)
	f.waitAPI(t)
	id := f.newKey(t, false)
	if status := f.setOllama(t, `"10.9.8.0/24"`, id); status != 200 {
		t.Fatalf("enable: %d", status)
	}
	if got := f.ollamaGet(t, "/api/tags"); got != 403 {
		t.Fatalf("client outside the networks: %d, want 403", got)
	}
	if status := f.setOllama(t, `"127.0.0.0/8"`, id); status != 200 {
		t.Fatalf("change networks: %d", status)
	}
	if got := f.ollamaGet(t, "/api/tags"); got != 200 {
		t.Fatalf("client inside: %d", got)
	}
	if status, _ := f.admin(t, "POST", "/admin/keys/"+id+"/revoke", ""); status != 200 && status != 204 {
		t.Fatalf("revoke: %d", status)
	}
	if got := f.ollamaGet(t, "/api/tags"); got != 401 {
		t.Fatalf("revoked key: %d, want 401", got)
	}
	if status, _ := f.admin(t, "POST", "/admin/settings/ollama", `{"enabled":false}`); status != 200 {
		t.Fatalf("disable: %d", status)
	}
	waitFor(t, "listener closed", func() bool { return !f.ollamaListening() })
}

func auditHasKey(t *testing.T, db, typ, keyID string) bool {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	found := false
	_, err = st.Verify(context.Background(), func(r store.Record) error {
		found = found || r.Event.Type == typ && r.Event.KeyID == keyID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func auditHasSubUser(t *testing.T, db, sub string) bool {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	found := false
	_, err = st.Verify(context.Background(), func(r store.Record) error {
		found = found || r.Event.SubUser == sub
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func bareOllamaCentral(t *testing.T) *central {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := &central{store: st, ollamaPort: freePort(t)}
	t.Cleanup(c.stopOllama)
	return c
}

// ollamaRunning reads the listener state like ollamaState, without needing a gateway for the key list.
func (c *central) ollamaRunning() (running bool, errCode string) {
	c.ollamaMu.Lock()
	defer c.ollamaMu.Unlock()
	return c.ollamaSrv != nil, c.ollamaErr
}

func TestApplyOllamaConcurrentStaysConsistent(t *testing.T) {
	c := bareOllamaCentral(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			in := ollamaSetting{CIDRs: []string{"127.0.0.0/8"}, KeyID: "k"}
			if i%2 == 0 {
				in.Enabled = true
			} else {
				in = ollamaSetting{CIDRs: []string{}}
			}
			if err := c.applyOllama(ctx, in, "test"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// Whatever order won, the running listener must match what was stored last.
	if running, _ := c.ollamaRunning(); running != c.loadOllama(ctx).Enabled {
		t.Fatalf("running=%v but stored enabled=%v", running, c.loadOllama(ctx).Enabled)
	}
}

func TestOllamaRunningFalseWhenListenerDiesAndRestarts(t *testing.T) {
	c := bareOllamaCentral(t)
	ctx := context.Background()
	on := ollamaSetting{Enabled: true, CIDRs: []string{"127.0.0.0/8"}, KeyID: "k"}
	if err := c.applyOllama(ctx, on, "test"); err != nil {
		t.Fatal(err)
	}
	if running, _ := c.ollamaRunning(); !running {
		t.Fatal("listener should run")
	}
	c.ollamaMu.Lock()
	_ = c.ollamaLn.Close() // Serve now fails without a deliberate shutdown
	c.ollamaMu.Unlock()
	waitFor(t, "running false", func() bool { running, _ := c.ollamaRunning(); return !running })
	if _, code := c.ollamaRunning(); code != "listener_failed" {
		t.Fatalf("error %q", code)
	}
	if err := c.applyOllama(ctx, on, "test"); err != nil {
		t.Fatal(err)
	}
	if running, _ := c.ollamaRunning(); !running {
		t.Fatal("restart failed")
	}
}
