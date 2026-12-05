package control_test

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"localaiserver/internal/agent"
	"net/http"
	"strings"
	"testing"
)

// rawPost sends body to path with the enrolled device certificate and returns the status.
func (f *fixture) rawPost(statePath, path, body string) int {
	f.t.Helper()
	state, err := agent.Load(statePath)
	if err != nil {
		f.t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(state.Identity.Certificate), []byte(state.PrivateKey))
	if err != nil {
		f.t.Fatal(err)
	}
	tc := f.client.Transport.(*http.Transport).TLSClientConfig.Clone()
	tc.Certificates = []tls.Certificate{pair}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: tc}, Timeout: f.client.Timeout}
	resp, err := c.Post(f.server.URL+path, "application/json", bytes.NewBufferString(body))
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func (f *fixture) storedReport(id string) map[string]any {
	f.t.Helper()
	status, data := f.admin("GET", "/admin/overview", "")
	if status != 200 {
		f.t.Fatalf("overview %d", status)
	}
	var out struct {
		Devices []struct {
			ID     string         `json:"id"`
			Report map[string]any `json:"report"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		f.t.Fatal(err)
	}
	for _, d := range out.Devices {
		if d.ID == id {
			return d.Report
		}
	}
	f.t.Fatalf("device %s missing", id)
	return nil
}

func TestHeartbeatTolerantReader(t *testing.T) {
	f := adminFixture(t)
	_, state := f.enrollOutbound("tolerant-1", "chat")
	tests := []struct {
		name, body string
		want       int
		state, err string
	}{
		{"unknown field", `{"ready":false,"future_field":{"x":1}}`, 200, "", ""},
		{"unknown report field", `{"report":{"state":"idle","cpus":2,"new_thing":true}}`, 200, "idle", ""},
		{"unknown error code", `{"report":{"state":"error","error":"brand_new_failure"}}`, 200, "error", "unknown_error"},
		{"unknown state", `{"report":{"state":"hibernating"}}`, 200, "unknown", ""},
		{"unknown backend", `{"report":{"state":"idle","backend":"quantum"}}`, 200, "idle", ""},
		{"bad engine version", `{"report":{"state":"idle","engine_version":"b1 evil"}}`, 400, "", ""},
		{"oversized gpu", `{"report":{"state":"idle","gpu":"` + strings.Repeat("g", 513) + `"}}`, 400, "", ""},
		{"out of range cpus", `{"report":{"state":"idle","cpus":70000}}`, 400, "", ""},
		{"trailing data", `{"ready":false} {}`, 400, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := f.rawPost(state, "/internal/heartbeat", tt.body); got != tt.want {
				t.Fatalf("status %d, want %d", got, tt.want)
			}
			if tt.want != 200 || tt.state == "" {
				return
			}
			r := f.storedReport("tolerant-1")
			if r["state"] != tt.state {
				t.Fatalf("state %v, want %s", r["state"], tt.state)
			}
			if got, _ := r["backend"].(string); got != "" {
				t.Fatalf("backend %q, want empty", got)
			}
			if got, _ := r["error"].(string); got != tt.err {
				t.Fatalf("error %q, want %q", got, tt.err)
			}
		})
	}
}

// A broken agent_version is dropped; it must not reject the heartbeat. Valid semver with "+" build data is kept.
func TestHeartbeatSanitizesAgentVersion(t *testing.T) {
	f := adminFixture(t)
	_, state := f.enrollOutbound("agentver-1", "chat")
	for body, want := range map[string]string{
		`{"report":{"state":"idle","agent_version":"1.2.0-rc.1+build.5"}}`:              "1.2.0-rc.1+build.5",
		`{"report":{"state":"idle","agent_version":"1 evil"}}`:                          "",
		`{"report":{"state":"idle","agent_version":"` + strings.Repeat("1", 65) + `"}}`: "",
	} {
		if got := f.rawPost(state, "/internal/heartbeat", body); got != 200 {
			t.Fatalf("%s: status %d", body, got)
		}
		if got, _ := f.storedReport("agentver-1")["agent_version"].(string); got != want {
			t.Fatalf("%s: stored %q, want %q", body, got, want)
		}
	}
}

func TestStrictAdminDecoding(t *testing.T) {
	f := adminFixture(t)
	body := `{"id":"strict-1","gateway":"` + f.server.URL + `","model":"chat","unknown":1}`
	if status, _ := f.admin("POST", "/admin/enroll", body); status != 400 {
		t.Fatalf("enroll with unknown field: %d", status)
	}
}
