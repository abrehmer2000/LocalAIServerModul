package control_test

import (
	"context"
	"path/filepath"
	"testing"

	"localaiserver/internal/management"
)

// A revoked device keeps no stored on-demand choice.
func TestRevokeDropsStoredOnDemandChoice(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-7", 1)
	f.capable(parent)
	if status, out := f.addModel("par-7", `{"model":"gemma-4-e2b","on_demand":true,"idle_seconds":300}`); status != 202 {
		t.Fatalf("add: %d %v", status, out)
	}
	grants := f.beat(parent, management.Heartbeat{}).SlotGrants
	if err := f.joinSlot(parent, grants[0].Token, filepath.Join(f.dir, "slot-revoke.json")); err != nil {
		t.Fatal(err)
	}
	node := grants[0].NodeID
	if d, _ := f.store.NodeDemands(context.Background()); !d[node].OnDemand {
		t.Fatalf("choice not stored: %v", d)
	}
	if status, data := f.admin("POST", "/admin/nodes/"+node+"/revoke", ""); status != 200 {
		t.Fatalf("revoke: %d %s", status, data)
	}
	if d, _ := f.store.NodeDemands(context.Background()); len(d) != 0 {
		t.Fatalf("choice of a revoked device kept: %v", d)
	}
}
