package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
	"localaiserver/internal/management"
)

// enrollWithCapacity enrolls an outbound node with the given grant and returns its state file.
func (f *fixture) enrollWithCapacity(id string, capacity int) string {
	f.t.Helper()
	body, _ := json.Marshal(map[string]any{"id": id, "gateway": f.server.URL, "model": "chat", "revision": "r1", "capacity": capacity})
	status, data := f.admin("POST", "/admin/enroll", string(body))
	var bundle control.Bundle
	if status != 201 || json.Unmarshal(data, &bundle) != nil {
		f.t.Fatalf("enroll %d %s", status, data)
	}
	state := filepath.Join(f.dir, id+".json")
	if err := agent.Join(context.Background(), bundle.Gateway, bundle.Token, f.c.ControlCACert, state); err != nil {
		f.t.Fatal(err)
	}
	return state
}

// beat sends one heartbeat as the node and returns the decoded response.
func (f *fixture) beat(statePath string, hb management.Heartbeat) management.HeartbeatResponse {
	f.t.Helper()
	st, err := agent.Load(statePath)
	if err != nil {
		f.t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(st.Identity.Certificate), []byte(st.PrivateKey))
	if err != nil {
		f.t.Fatal(err)
	}
	tc := f.client.Transport.(*http.Transport).TLSClientConfig.Clone()
	tc.Certificates = []tls.Certificate{pair}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: tc}, Timeout: f.client.Timeout}
	body, _ := json.Marshal(hb)
	resp, err := c.Post(f.server.URL+"/internal/heartbeat", "application/json", bytes.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out management.HeartbeatResponse
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil {
		f.t.Fatalf("heartbeat status %d", resp.StatusCode)
	}
	return out
}

func (f *fixture) poolCapacity(id string) int {
	for _, s := range f.g.Pool().Snapshot() {
		if s.ID == id {
			return s.Capacity
		}
	}
	return -1
}

func TestSetCapacityGrant(t *testing.T) {
	f := adminFixture(t)
	state := f.enrollWithCapacity("cap-0", 4)
	running := func(slots int) management.Heartbeat {
		return management.Heartbeat{Ready: true, Report: &management.Report{State: management.StateRunning, Slots: slots}}
	}
	if f.beat(state, running(4)).Capacity != 4 || f.poolCapacity("cap-0") != 4 {
		t.Fatal("initial grant not reported")
	}
	for _, body := range []string{`{"capacity":0}`, `{"capacity":129}`, `{"capacity":-1}`, `{"capacity":2,"x":1}`, `{}`} {
		if status, _ := f.admin("POST", "/admin/nodes/cap-0/capacity", body); status != 400 {
			t.Fatalf("%s: status %d", body, status)
		}
	}
	// Lowering clamps the live pool capacity at once, without waiting for the agent.
	if status, data := f.admin("POST", "/admin/nodes/cap-0/capacity", `{"capacity":2}`); status != 200 {
		t.Fatalf("lower: %d %s", status, data)
	}
	if got := f.poolCapacity("cap-0"); got != 2 {
		t.Fatalf("pool capacity after lowering: %d", got)
	}
	if got := f.beat(state, running(4)); got.Capacity != 2 || f.poolCapacity("cap-0") != 2 {
		t.Fatalf("report above lowered grant: response %d, pool %d", got.Capacity, f.poolCapacity("cap-0"))
	}
	// Raising becomes visible with the next report of more slots, never beyond the grant.
	if status, _ := f.admin("POST", "/admin/nodes/cap-0/capacity", `{"capacity":8}`); status != 200 {
		t.Fatal("raise failed")
	}
	if f.poolCapacity("cap-0") != 2 {
		t.Fatal("raise must wait for the agent report")
	}
	if got := f.beat(state, running(6)); got.Capacity != 8 || f.poolCapacity("cap-0") != 6 {
		t.Fatalf("after raise: response %d, pool %d", got.Capacity, f.poolCapacity("cap-0"))
	}
	if f.beat(state, running(20)); f.poolCapacity("cap-0") != 8 {
		t.Fatalf("grant exceeded: %d", f.poolCapacity("cap-0"))
	}
	recs, _ := f.store.Recent(context.Background(), 100)
	changed := 0
	for _, r := range recs {
		if r.Event.Type == "node.grant_changed" && r.Event.NodeID == "cap-0" {
			changed++
		}
	}
	if changed != 2 {
		t.Fatalf("audit events: %d", changed)
	}
}

func TestSetCapacityUnknownAndRevoked(t *testing.T) {
	f := adminFixture(t)
	f.enrollWithCapacity("cap-1", 2)
	if status, _ := f.admin("POST", "/admin/nodes/nobody/capacity", `{"capacity":2}`); status != 404 {
		t.Fatalf("unknown node: %d", status)
	}
	if status, _ := f.admin("POST", "/admin/nodes/cap-1/revoke", `{}`); status != 200 {
		t.Fatal("revoke failed")
	}
	if status, _ := f.admin("POST", "/admin/nodes/cap-1/capacity", `{"capacity":3}`); status != 404 {
		t.Fatalf("revoked node: %d", status)
	}
}

func TestHeartbeatResponseCapacityWire(t *testing.T) {
	var old struct {
		Lease int `json:"lease_seconds"`
	}
	b, _ := json.Marshal(management.HeartbeatResponse{Lease: 20, Capacity: 3})
	if err := json.Unmarshal(b, &old); err != nil || old.Lease != 20 {
		t.Fatalf("old agent decode: %v %+v", err, old)
	}
	var fromOld management.HeartbeatResponse
	if err := json.Unmarshal([]byte(`{"lease_seconds":20}`), &fromOld); err != nil || fromOld.Capacity != 0 {
		t.Fatalf("old gateway decode: %v %+v", err, fromOld)
	}
}
