package control_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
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

// capable makes the central see a parent whose agent applies slot grants, as every current agent reports.
func (f *fixture) capable(parent string) {
	f.t.Helper()
	f.beat(parent, management.Heartbeat{Report: &management.Report{State: management.StateIdle, SlotGrants: true}})
}

func TestSlotGrantOnlyToParentAndSingleUse(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-1", 1)
	other := f.enrollWithCapacity("par-2", 1)
	f.capable(parent)
	f.capable(other)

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
	// Not lost with the first delivery: it comes again until the agent acknowledges it.
	if again := f.beat(parent, management.Heartbeat{}).SlotGrants; len(again) != 1 || again[0] != grants[0] {
		t.Fatalf("grant not repeated: %v", again)
	}

	// The token enrolls exactly once and the slot device is a node of its own, grouped under the machine.
	state := filepath.Join(f.dir, "slot2.json")
	if err := f.joinSlot(parent, grants[0].Token, state); err != nil {
		t.Fatal(err)
	}
	if err := f.joinSlot(parent, grants[0].Token, state+"2"); err == nil {
		t.Fatal("grant token used twice")
	}
	ack := management.Heartbeat{SlotAcks: []management.SlotAck{{NodeID: grants[0].NodeID, OK: true}}}
	if done := f.beat(parent, ack).SlotGrants; len(done) != 0 {
		t.Fatalf("acknowledged grant still delivered: %v", done)
	}
	st, _ := agent.Load(state)
	if n := st.Identity.Node; n.DeviceID != "par-1" || n.Slot != 2 || n.Model != "gemma-4-e2b" {
		t.Fatalf("slot node: %+v", n)
	}
}

func TestSlotGrantLimitsAndRevoke(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-3", 1)
	f.capable(parent)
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
	if err := f.joinSlot(parent, grants[0].Token, slot); err != nil {
		t.Fatal(err)
	}
	f.beat(parent, management.Heartbeat{SlotAcks: []management.SlotAck{{NodeID: grants[0].NodeID, OK: true}}})
	if status, _ := f.admin("POST", "/admin/nodes/"+grants[0].NodeID+"/revoke", `{}`); status != 200 {
		t.Fatal("revoke failed")
	}
	// Listed with every heartbeat until the agent confirms it has stopped the slot, then never again.
	for range 2 {
		if got := f.beat(parent, management.Heartbeat{}).RevokedSlots; len(got) != 1 || got[0] != grants[0].NodeID {
			t.Fatalf("parent is not told about the revoked slot: %v", got)
		}
	}
	if got := f.beat(parent, management.Heartbeat{DroppedSlots: []string{grants[0].NodeID}}).RevokedSlots; len(got) != 0 {
		t.Fatalf("dropped slot listed again: %v", got)
	}
	if got := f.beat(parent, management.Heartbeat{}).RevokedSlots; len(got) != 0 {
		t.Fatalf("dropped slot listed again: %v", got)
	}
	if status, out := f.addModel("par-3", `{"model":"gemma-4-e2b"}`); status != 202 || out["slot"] != float64(2) {
		t.Fatalf("freed slot not reused: %d %v", status, out)
	}
}

func TestSlotGrantRejections(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-4", 1)
	f.capable(parent)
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
	if err := f.joinSlot(parent, grants[0].Token, slot); err != nil {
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

// overviewGrants returns the slot grants of the overview and the can_add_model flag of device id.
func (f *fixture) overviewGrants(id string) (grants []map[string]any, canAdd bool) {
	f.t.Helper()
	status, data := f.admin("GET", "/admin/overview", "")
	var out struct {
		Grants  []map[string]any `json:"slot_grants"`
		Devices []struct {
			ID  string `json:"id"`
			Can bool   `json:"can_add_model"`
		} `json:"devices"`
	}
	if status != 200 || json.Unmarshal(data, &out) != nil {
		f.t.Fatalf("overview %d %s", status, data)
	}
	for _, d := range out.Devices {
		if d.ID == id {
			canAdd = d.Can
		}
	}
	return out.Grants, canAdd
}

func TestSlotGrantFailureRetryAndDiscard(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-5", 1)
	f.capable(parent)
	_, out := f.addModel("par-5", `{"model":"gemma-4-e2b"}`)
	oldID := out["node_id"].(string)
	if g, _ := f.overviewGrants("par-5"); len(g) != 1 || g[0]["state"] != "pending" || g[0]["slot"] != float64(2) {
		t.Fatalf("pending grant not listed: %v", g)
	}
	oldToken := f.beat(parent, management.Heartbeat{}).SlotGrants[0].Token

	fail := management.Heartbeat{SlotAcks: []management.SlotAck{{NodeID: oldID, ErrorCode: management.SlotErrorJoin}}}
	if g := f.beat(parent, fail).SlotGrants; len(g) != 0 {
		t.Fatalf("failed grant delivered again: %v", g)
	}
	g, _ := f.overviewGrants("par-5")
	if len(g) != 1 || g[0]["state"] != "failed" || g[0]["error"] != management.SlotErrorJoin || g[0]["model"] != "gemma-4-e2b" {
		t.Fatalf("failed grant not listed: %v", g)
	}
	// The failed grant still holds slot 2.
	if _, o := f.addModel("par-5", `{"model":"gemma-4-e2b"}`); o["slot"] != float64(3) {
		t.Fatalf("slot of a failed grant handed out again: %v", o)
	}

	status, retry := f.admin("POST", "/admin/slot-grants/"+oldID+"/retry", `{}`)
	var fresh map[string]any
	_ = json.Unmarshal(retry, &fresh)
	if status != 202 || fresh["slot"] != float64(2) || fresh["node_id"] == oldID {
		t.Fatalf("retry: %d %s", status, retry)
	}
	if err := f.joinSlot(parent, oldToken, filepath.Join(f.dir, "old.json")); err == nil {
		t.Fatal("old join token still valid after retry")
	}
	var again []management.SlotGrant
	for _, g := range f.beat(parent, management.Heartbeat{}).SlotGrants {
		if g.Slot == 2 {
			again = append(again, g)
		}
	}
	if len(again) != 1 || again[0].NodeID != fresh["node_id"] {
		t.Fatalf("re-issued grant not delivered: %v", again)
	}

	status, _ = f.admin("POST", "/admin/slot-grants/"+again[0].NodeID+"/discard", `{}`)
	if status != 200 {
		t.Fatalf("discard: %d", status)
	}
	if err := f.joinSlot(parent, again[0].Token, filepath.Join(f.dir, "new.json")); err == nil {
		t.Fatal("join token still valid after discard")
	}
	if _, o := f.addModel("par-5", `{"model":"gemma-4-e2b"}`); o["slot"] != float64(2) {
		t.Fatalf("slot not free after discard: %v", o)
	}
	if status, _ = f.admin("POST", "/admin/slot-grants/nobody/discard", `{}`); status != 404 {
		t.Fatalf("unknown grant: %d", status)
	}
}

func TestSlotGrantAckOfForeignDeviceIgnored(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-6", 1)
	other := f.enrollWithCapacity("par-7", 1)
	f.capable(parent)
	_, out := f.addModel("par-6", `{"model":"gemma-4-e2b"}`)
	f.beat(other, management.Heartbeat{SlotAcks: []management.SlotAck{{NodeID: out["node_id"].(string), OK: true}}})
	if g := f.beat(parent, management.Heartbeat{}).SlotGrants; len(g) != 1 {
		t.Fatalf("a foreign device ended the grant: %v", g)
	}
}

func TestSlotGrantGate(t *testing.T) {
	f := adminFixture(t)
	old := f.enrollWithCapacity("par-8", 1) // reports no slot capability
	f.beat(old, management.Heartbeat{Report: &management.Report{State: management.StateIdle}})
	if status, out := f.addModel("par-8", `{"model":"gemma-4-e2b"}`); status != 409 || out["error"] != "agent_update_required" {
		t.Fatalf("old agent: %d %v", status, out)
	}
	if _, can := f.overviewGrants("par-8"); can {
		t.Fatal("add button offered for an old agent")
	}
	f.capable(old)
	if _, can := f.overviewGrants("par-8"); !can {
		t.Fatal("add button hidden for a capable agent")
	}

	// The embedding companion is a machine of its own without slots.
	body, _ := json.Marshal(map[string]any{"id": "emb-1", "gateway": f.server.URL, "model": "local-embedding-gguf", "revision": "r1"})
	status, data := f.admin("POST", "/admin/enroll", string(body))
	var bundle control.Bundle
	if status != 201 || json.Unmarshal(data, &bundle) != nil {
		t.Fatalf("enroll embedding %d %s", status, data)
	}
	state := filepath.Join(f.dir, "emb.json")
	if err := agent.Join(context.Background(), bundle.Gateway, bundle.Token, f.c.ControlCACert, state); err != nil {
		t.Fatal(err)
	}
	f.capable(state)
	if status, out := f.addModel("emb-1", `{"model":"gemma-4-e2b"}`); status != 409 || out["error"] != "outbound_agent_required" {
		t.Fatalf("embedding companion as host: %d %v", status, out)
	}
}

// The on-demand choice made when a model is added is stored and used by the slot's first plan; the answer only
// reports what was stored.
func TestSlotGrantStoresOnDemandChoice(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-6", 1)
	f.capable(parent)
	status, out := f.addModel("par-6", `{"model":"gemma-4-e2b","on_demand":false,"idle_seconds":300}`)
	if status != 202 || out["on_demand"] != false || out["idle_seconds"] != float64(300) {
		t.Fatalf("add: %d %v", status, out)
	}
	if _, noChoice := f.addModel("par-6", `{"model":"gemma-4-e4b"}`); noChoice["on_demand"] != nil {
		t.Fatalf("answer reports a choice that was not stored: %v", noChoice)
	}
	grants := f.beat(parent, management.Heartbeat{}).SlotGrants
	if err := f.joinSlot(parent, grants[0].Token, filepath.Join(f.dir, "slot-demand.json")); err != nil {
		t.Fatal(err)
	}
	f.beat(parent, management.Heartbeat{SlotAcks: []management.SlotAck{{NodeID: grants[0].NodeID, OK: true}}})
	status, data := f.admin("POST", "/admin/nodes/"+grants[0].NodeID+"/action", `{"action":"stop"}`)
	var p struct {
		OnDemand    bool `json:"on_demand"`
		IdleSeconds int  `json:"idle_seconds"`
	}
	if status != 202 || json.Unmarshal(data, &p) != nil || p.OnDemand || p.IdleSeconds != 300 {
		t.Fatalf("stored choice not used: %d %s", status, data)
	}
}
