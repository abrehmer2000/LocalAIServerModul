package control_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"localaiserver/internal/apikey"
)

// keyCall sends one request with bearer and returns status, body and the response.
func (f *fixture) keyCall(method, path, bearer, body string) (int, string, *http.Response) {
	f.t.Helper()
	req, _ := http.NewRequest(method, f.server.URL+path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data), resp
}

func (f *fixture) newKey(admin string, owner string, isAdmin bool) (id, plain string) {
	f.t.Helper()
	payload, _ := json.Marshal(map[string]any{"owner": owner, "admin": isAdmin})
	status, body, resp := f.keyCall("POST", "/admin/keys", admin, string(payload))
	if status != 201 || resp.Header.Get("Cache-Control") != "no-store" {
		f.t.Fatalf("create key: %d %s", status, body)
	}
	var out struct{ ID, Key string }
	_ = json.Unmarshal([]byte(body), &out)
	return out.ID, out.Key
}

// rootKey stores an admin key in the database and makes the live ring and control service use it.
func (f *fixture) rootKey() string {
	f.t.Helper()
	ring := f.g.Keys()
	f.control.SetKeyRing(ring)
	root, hash, _ := apikey.New()
	rec := apikey.Record{ID: "root", Owner: "root", Admin: true, SHA256: hash}
	if err := f.store.CreateKey(context.Background(), rec, "test"); err != nil {
		f.t.Fatal(err)
	}
	db, _ := f.store.Keys(context.Background())
	ring.Replace(apikey.Combine(apikey.FromConfig(f.c.Keys), db))
	return root
}

func TestKeyLifecycleAuditAndImmediateRevocation(t *testing.T) {
	f := setup(t)
	root := f.rootKey()

	id, plain := f.newKey(root, "team-a", false)
	if !strings.HasPrefix(plain, apikey.Prefix) {
		t.Fatalf("no key returned: %q", plain)
	}
	if status, _, _ := f.keyCall("GET", "/v1/models", plain, ""); status != 200 {
		t.Fatalf("new key unusable: %d", status)
	}
	if status, _, _ := f.keyCall("GET", "/admin/keys", plain, ""); status != 403 {
		t.Fatalf("app key reached admin API: %d", status)
	}
	_, list, _ := f.keyCall("GET", "/admin/keys", root, "")
	if strings.Contains(list, plain) || strings.Contains(list, apikey.Hash(plain)) || !strings.Contains(list, id) {
		t.Fatalf("listing leaks secrets or misses key: %s", list)
	}
	if status, _, _ := f.keyCall("POST", "/admin/keys/"+id+"/revoke", root, ""); status != 200 {
		t.Fatal("revoke failed")
	}
	if status, _, _ := f.keyCall("GET", "/v1/models", plain, ""); status != 401 {
		t.Fatalf("revoked key still works: %d", status)
	}
	recent, _ := f.store.Recent(context.Background(), 50)
	var created, revoked bool
	for _, r := range recent {
		created = created || r.Event.Type == "admin.key_created" && r.Event.KeyID == id
		revoked = revoked || r.Event.Type == "admin.key_revoked" && r.Event.KeyID == id
		if raw, _ := json.Marshal(r); strings.Contains(string(raw), plain) {
			t.Fatal("plaintext key in audit")
		}
	}
	if !created || !revoked {
		t.Fatalf("missing audit events created=%v revoked=%v", created, revoked)
	}
}

func TestKeyRevocationGuards(t *testing.T) {
	f := setup(t)
	root := f.rootKey()
	for _, c := range []struct{ name, id string }{{"config key", "app"}, {"last admin", "root"}} {
		status, body, _ := f.keyCall("POST", "/admin/keys/"+c.id+"/revoke", root, "")
		if status != 409 {
			t.Fatalf("%s: status %d %s", c.name, status, body)
		}
	}
	if status, _, _ := f.keyCall("POST", "/admin/keys/missing/revoke", root, ""); status != 404 {
		t.Fatal("unknown key not 404")
	}
	if status, _, _ := f.keyCall("POST", "/admin/keys", root, `{"owner":"bad owner"}`); status != 400 {
		t.Fatal("invalid owner accepted")
	}
	_, second := f.newKey(root, "ops", true)
	if status, _, _ := f.keyCall("POST", "/admin/keys/root/revoke", second, ""); status != 200 {
		t.Fatal("revoking one of two admins failed")
	}
}

func TestKeyRingReplaceUnderConcurrentRequests(t *testing.T) {
	f := setup(t)
	ring := f.g.Keys()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				f.keyCall("GET", "/v1/models", key, "")
			}
		}()
	}
	for range 20 {
		ring.Replace(apikey.FromConfig(f.c.Keys))
	}
	wg.Wait()
}
