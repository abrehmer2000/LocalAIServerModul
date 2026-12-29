package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/store"
)

// call sends one authenticated request and decodes a JSON answer.
func call(t *testing.T, method, url, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s %s: %v %s", method, url, err, raw)
	}
	return resp, out
}

func TestCapabilitiesTellVisionAndSlots(t *testing.T) {
	url, g := visionGateway(t, http.NotFoundHandler())
	resp, out := call(t, "GET", url+"/v1/models/chat/capabilities", "")
	c, _ := out["capabilities"].(map[string]any)
	if resp.StatusCode != 200 || c["vision"] != true || c["slots_total"] != 1.0 || c["revision"] != "r" || c["state"] != "ready" {
		t.Fatalf("chat: %d %v", resp.StatusCode, out)
	}
	if out["import_leases"] != false {
		t.Fatalf("leases offered without a store: %v", out)
	}
	// A restart does not take the ability away; image requests get a retryable 503 meanwhile.
	g.pool.Heartbeat("v", false, time.Minute)
	if _, out = call(t, "GET", url+"/v1/models/chat/capabilities", ""); out["capabilities"].(map[string]any)["vision"] != true {
		t.Fatalf("restarting: %v", out)
	}
	if _, out = call(t, "GET", url+"/v1/models/other/capabilities", ""); out["capabilities"].(map[string]any)["vision"] != false {
		t.Fatalf("text model: %v", out)
	}
	if resp, _ = call(t, "GET", url+"/v1/models/nope/capabilities", ""); resp.StatusCode != 404 {
		t.Fatalf("unknown model: %d", resp.StatusCode)
	}
}

// Clients poll the route every few seconds; only the first read per minute reaches the audit.
func TestCapabilitiesPollingDoesNotFloodTheAudit(t *testing.T) {
	url, audit := setup(t, nil)
	for range 5 {
		call(t, "GET", url+"/v1/models/chat/capabilities", "")
	}
	audit.mu.Lock()
	defer audit.mu.Unlock()
	if len(audit.events) != 1 || audit.events[0].Type != "capabilities.viewed" || audit.events[0].Model != "chat" {
		t.Fatalf("audit %+v", audit.events)
	}
}

func TestCapabilitiesAndLeasesNeedAKey(t *testing.T) {
	url, _ := setup(t, nil)
	for _, c := range [][2]string{
		{"GET", "/v1/models/chat/capabilities"},
		{"POST", "/v1/import-leases"},
		{"PUT", "/v1/import-leases/x"},
		{"DELETE", "/v1/import-leases/x"},
	} {
		req, _ := http.NewRequest(c[0], url+c[1], nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 || resp.Header.Get(errorCodeHeader) != "unauthorized" {
			t.Errorf("%v without key: %d %q", c, resp.StatusCode, resp.Header.Get(errorCodeHeader))
		}
	}
}

func leaseGateway(t *testing.T) (string, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g, err := New(cfg(node("n", "http://127.0.0.1:1")), st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	return s.URL, st
}

func TestImportLeaseLifecycle(t *testing.T) {
	url, st := leaseGateway(t)
	if _, out := call(t, "GET", url+"/v1/models/chat/capabilities", ""); out["import_leases"] != true {
		t.Fatalf("not announced: %v", out)
	}
	resp, out := call(t, "POST", url+"/v1/import-leases", `{"ttl_seconds":120}`)
	id, _ := out["id"].(string)
	// Clients accept 1 to 32 characters.
	if resp.StatusCode != 200 || len(id) != 32 || out["ttl_seconds"] != 120.0 {
		t.Fatalf("create: %d %v", resp.StatusCode, out)
	}
	if resp, out = call(t, "PUT", url+"/v1/import-leases/"+id, `{"ttl_seconds":60}`); resp.StatusCode != 200 || out["id"] != id {
		t.Fatalf("renew: %d %v", resp.StatusCode, out)
	}
	if leases, _ := st.ImportLeases(context.Background()); len(leases) != 1 || leases[0].KeyID != "app-01" {
		t.Fatalf("stored: %+v", leases)
	}
	if resp, out = call(t, "DELETE", url+"/v1/import-leases/"+id, ""); resp.StatusCode != 200 || out["released"] != true {
		t.Fatalf("release: %d %v", resp.StatusCode, out)
	}
	if resp, out = call(t, "DELETE", url+"/v1/import-leases/"+id, ""); resp.StatusCode != 200 || out["released"] != false {
		t.Fatalf("second release: %d %v", resp.StatusCode, out)
	}
	if resp, _ = call(t, "PUT", url+"/v1/import-leases/"+id, `{"ttl_seconds":60}`); resp.StatusCode != 404 {
		t.Fatalf("renewal of a released lease: %d", resp.StatusCode)
	}
}

func TestImportLeaseRejectsBadInput(t *testing.T) {
	url, _ := leaseGateway(t)
	for _, body := range []string{`{"ttl_seconds":0}`, `{"ttl_seconds":301}`, `{"ttl_seconds":"x"}`, `{`} {
		if resp, out := call(t, "POST", url+"/v1/import-leases", body); resp.StatusCode != 400 {
			t.Errorf("%s: %d %v", body, resp.StatusCode, out)
		}
	}
	if resp, _ := call(t, "PUT", url+"/v1/import-leases/a%20b", `{"ttl_seconds":5}`); resp.StatusCode != 400 {
		t.Errorf("bad id: %d", resp.StatusCode)
	}
	if resp, out := call(t, "POST", url+"/v1/import-leases", ""); resp.StatusCode != 200 || out["ttl_seconds"] != 120.0 {
		t.Errorf("empty body: %d %v", resp.StatusCode, out)
	}
}

// The body code stays as it was; the header carries the shared name, also for /v1/messages, which has no code.
func TestSharedErrorCodeHeader(t *testing.T) {
	url, _ := setup(t, nil)
	for _, c := range []struct{ path, body, want string }{
		{"/v1/chat/completions", chatImage, "vision_not_supported"},
		{"/v1/messages", msgImage, "vision_not_supported"},
		{"/v1/chat/completions", `{"model":"chat","messages":[]}`, "invalid_request"},
		{"/v1/messages", `{"model":"chat","max_tokens":8,"messages":[]}`, "invalid_request"},
		{"/v1/chat/completions", `{"model":"nope","messages":[{"role":"user","content":"x"}]}`, "model_not_found"},
	} {
		req, _ := http.NewRequest("POST", url+c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := resp.Header.Get(errorCodeHeader); got != c.want {
			t.Errorf("%s: header %q, want %q (HTTP %d)", c.path, got, c.want, resp.StatusCode)
		}
	}
	if got := sharedCode("context_too_large"); got != "context_length_exceeded" {
		t.Errorf("context: %q", got)
	}
}
