package control_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
)

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timeout waiting for %s", what)
}

// TestAgentStartsAndStopsGrantedSlot runs the whole path: the central grants a model, the agent enrolls and starts
// the slot (own identity, own engine port base + 16 * slot) and drops it again when the administrator revokes it.
func TestAgentStartsAndStopsGrantedSlot(t *testing.T) {
	f := adminFixture(t)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + probe.Addr().String()
	probe.Close()
	dir := t.TempDir()
	body, _ := json.Marshal(map[string]any{"id": "mach-1", "gateway": f.server.URL, "model": "gemma-4-e2b", "revision": "r1"})
	status, data := f.admin("POST", "/admin/enroll", string(body))
	var bundle control.Bundle
	if status != 201 || json.Unmarshal(data, &bundle) != nil {
		t.Fatalf("enroll %d %s", status, data)
	}
	if err = agent.Join(context.Background(), bundle.Gateway, bundle.Token, f.c.ControlCACert, agent.SlotStatePath(dir, 0)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host := agent.NewSlotHost(dir, base, "", filepath.Join(dir, "models"))
	if err = host.StartAll(ctx, []agent.SlotSpec{{Index: 0}}); err != nil {
		t.Fatal(err)
	}
	defer host.StopAll()

	var out map[string]any
	waitUntil(t, "the agent's first report", func() bool { // the central offers models once the agent reports its capability
		var status int
		status, out = f.addModel("mach-1", `{"model":"gemma-4-e4b"}`)
		return status == 202
	})
	waitUntil(t, "slot 2 started", func() bool { return host.Slot(2) != nil })
	if !host.HasState(2) {
		t.Fatal("slot 2 has no identity")
	}
	// The slot is a device of its own, grouped under the machine, and the machine reports its memory ledger.
	waitUntil(t, "ledger and slot in the overview", func() bool {
		_, data := f.admin("GET", "/admin/overview", "")
		return bytes.Contains(data, []byte(`"device_id":"mach-1"`)) && bytes.Contains(data, []byte(`"ledger":{`))
	})

	if status, _ = f.admin("POST", "/admin/nodes/"+out["node_id"].(string)+"/revoke", `{}`); status != 200 {
		t.Fatalf("revoke %d", status)
	}
	waitUntil(t, "slot 2 stopped", func() bool { return host.Slot(2) == nil && !host.HasState(2) })
	if host.Slot(0) == nil {
		t.Fatal("the main model must keep running")
	}
}

// TestCorruptSlotStateDoesNotKeepMainModelDown: a damaged identity of a granted slot is skipped, slot 0 still starts.
func TestCorruptSlotStateDoesNotKeepMainModelDown(t *testing.T) {
	f := adminFixture(t)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + probe.Addr().String()
	probe.Close()
	dir := t.TempDir()
	body, _ := json.Marshal(map[string]any{"id": "mach-2", "gateway": f.server.URL, "model": "gemma-4-e2b", "revision": "r1"})
	status, data := f.admin("POST", "/admin/enroll", string(body))
	var bundle control.Bundle
	if status != 201 || json.Unmarshal(data, &bundle) != nil {
		t.Fatalf("enroll %d %s", status, data)
	}
	if err = agent.Join(context.Background(), bundle.Gateway, bundle.Token, f.c.ControlCACert, agent.SlotStatePath(dir, 0)); err != nil {
		t.Fatal(err)
	}
	bad := agent.SlotStatePath(dir, 2)
	if err = os.MkdirAll(filepath.Dir(bad), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(bad, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host := agent.NewSlotHost(dir, base, "", filepath.Join(dir, "models"))
	if err = host.StartAll(ctx, []agent.SlotSpec{{Index: 2}, {Index: 0}}); err != nil {
		t.Fatalf("a broken granted slot stopped the main model: %v", err)
	}
	defer host.StopAll()
	if host.Slot(0) == nil || host.Slot(2) != nil {
		t.Fatalf("slot 0 = %v, slot 2 = %v", host.Slot(0), host.Slot(2))
	}
}
