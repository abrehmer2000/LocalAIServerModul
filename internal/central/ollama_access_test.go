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
	// A client's own Bearer key still wins and is checked normally.
	req, _ := http.NewRequest("GET", "http://127.0.0.1:"+strconv.Itoa(f.ollama)+"/api/tags", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("wrong own key: %d, want 401", resp.StatusCode)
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
