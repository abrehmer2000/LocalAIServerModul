package control_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"localaiserver/internal/agent"
	"localaiserver/internal/management"
)

// addModel asks for a further model on a machine and returns the status and the decoded answer.
func (f *fixture) addModel(parent, body string) (int, map[string]any) {
	f.t.Helper()
	status, data := f.admin("POST", "/admin/devices/"+parent+"/models", body)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return status, out
}

func TestSlotGrantOnlyToParentAndSingleUse(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-1", 1)
	other := f.enrollWithCapacity("par-2", 1)

	status, out := f.addModel("par-1", `{"model":"gemma-4-e2b"}`)
	if status != 202 || out["slot"] != float64(2) || out["state"] != "pending" {
		t.Fatalf("add: %d %v", status, out)
	}
	if grants := f.beat(other, management.Heartbeat{}).SlotGrants; len(grants) != 0 {
		t.Fatalf("a foreign device got grants: %v", grants)
	}
	grants := f.beat(parent, management.Heartbeat{}).SlotGrants
	if len(grants) != 1 || grants[0].Slot != 2 || grants[0].NodeID != out["node_id"] || grants[0].Token == "" {
		t.Fatalf("parent grants: %+v", grants)
	}
	if again := f.beat(parent, management.Heartbeat{}).SlotGrants; len(again) != 0 {
		t.Fatalf("grant delivered twice: %v", again)
	}

	// The token enrolls exactly once and the slot device is a node of its own, grouped under the machine.
	state := filepath.Join(f.dir, "slot2.json")
	if err := agent.Join(context.Background(), f.server.URL, grants[0].Token, f.c.ControlCACert, state); err != nil {
		t.Fatal(err)
	}
	if err := agent.Join(context.Background(), f.server.URL, grants[0].Token, f.c.ControlCACert, state+"2"); err == nil {
		t.Fatal("grant token used twice")
	}
	st, _ := agent.Load(state)
	if n := st.Identity.Node; n.DeviceID != "par-1" || n.Slot != 2 || n.Model != "gemma-4-e2b" {
		t.Fatalf("slot node: %+v", n)
	}
}

func TestSlotGrantLimitsAndRevoke(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-3", 1)
	first, _ := f.addModel("par-3", `{"model":"gemma-4-e2b"}`)
	second, out := f.addModel("par-3", `{"model":"gemma-4-e4b"}`)
	if first != 202 || second != 202 || out["slot"] != float64(3) {
		t.Fatalf("two slots expected, got %d %d %v", first, second, out)
	}
	if status, _ := f.addModel("par-3", `{"model":"gemma-4-e2b"}`); status != 409 {
		t.Fatalf("third added model: %d", status)
	}
	grants := f.beat(parent, management.Heartbeat{}).SlotGrants
	if len(grants) != 2 {
		t.Fatalf("grants: %+v", grants)
	}
	slot := filepath.Join(f.dir, "slot.json")
	if err := agent.Join(context.Background(), f.server.URL, grants[0].Token, f.c.ControlCACert, slot); err != nil {
		t.Fatal(err)
	}
	if status, _ := f.admin("POST", "/admin/nodes/"+grants[0].NodeID+"/revoke", `{}`); status != 200 {
		t.Fatal("revoke failed")
	}
	if got := f.beat(parent, management.Heartbeat{}).RevokedSlots; len(got) != 1 || got[0] != grants[0].NodeID {
		t.Fatalf("parent is not told about the revoked slot: %v", got)
	}
	if status, out := f.addModel("par-3", `{"model":"gemma-4-e2b"}`); status != 202 || out["slot"] != float64(2) {
		t.Fatalf("freed slot not reused: %d %v", status, out)
	}
}

func TestSlotGrantRejections(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-4", 1)
	// A local model needs the file path on the machine; a catalog download has no path; unknown fields are refused.
	for _, body := range []string{
		`{"model":"nope"}`,
		`{"model":"local-gguf"}`,
		`{"model":"gemma-4-e2b","existing_model":"/x.gguf"}`,
		`{"model":"gemma-4-e2b","x":1}`,
		`{"model":"local-gguf","existing_model":"models/m.gguf"}`, // relative
		`{"model":"local-gguf","existing_model":"/srv/m.bin"}`,    // not a .gguf
	} {
		if status, _ := f.addModel("par-4", body); status != 400 {
			t.Fatalf("%s: %d", body, status)
		}
	}
	if status, _ := f.addModel("nobody", `{"model":"gemma-4-e2b"}`); status != 404 {
		t.Fatalf("unknown machine: %d", status)
	}
	// A slot device cannot host slots itself.
	_, out := f.addModel("par-4", `{"model":"gemma-4-e2b"}`)
	grants := f.beat(parent, management.Heartbeat{}).SlotGrants
	slot := filepath.Join(f.dir, "child.json")
	if err := agent.Join(context.Background(), f.server.URL, grants[0].Token, f.c.ControlCACert, slot); err != nil {
		t.Fatal(err)
	}
	if status, _ := f.addModel(out["node_id"].(string), `{"model":"gemma-4-e2b"}`); status != 409 {
		t.Fatalf("slot device as host: %d", status)
	}
	// Revoking the machine revokes its slots.
	f.admin("POST", "/admin/nodes/par-4/revoke", `{}`)
	if status, _ := f.admin("POST", "/admin/nodes/"+out["node_id"].(string)+"/revoke", `{}`); status != 409 {
		t.Fatalf("slot of a revoked machine still active: %d", status)
	}
}
