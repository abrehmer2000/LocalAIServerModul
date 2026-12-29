package control_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/management"
	"localaiserver/internal/store"
)

func (f *fixture) act(body string) (int, string) {
	f.t.Helper()
	status, data := f.admin("POST", "/admin/nodes/imp-1/action", body)
	return status, string(data)
}

// importFixture has the node imp-1 with a stored plan and one announced import.
func importFixture(t *testing.T, action string) *fixture {
	t.Helper()
	f := adminFixture(t)
	f.enrollOutbound("imp-1", "gemma-4-e2b")
	ctx := context.Background()
	if err := f.store.SetPlan(ctx, "imp-1", management.Plan{Generation: "op_1", Action: action, GPU: "auto"}, "admin:x", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateImportLease(ctx, "lease-1", "app", time.Minute, store.Event{}); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestRunningImportBlocksStopUntilReleased(t *testing.T) {
	f := importFixture(t, "start")
	for _, action := range []string{"stop", "start"} {
		if status, out := f.act(`{"action":"` + action + `"}`); status != 409 || !strings.Contains(out, "import_running") {
			t.Fatalf("%s during an import: %d %s", action, status, out)
		}
	}
	status, data := f.admin("GET", "/admin/import-leases", "")
	var list struct {
		Leases []management.ImportLease `json:"import_leases"`
	}
	if json.Unmarshal(data, &list) != nil || status != 200 || len(list.Leases) != 1 || list.Leases[0].ID != "lease-1" {
		t.Fatalf("list: %d %s", status, data)
	}
	if status, _ = f.admin("DELETE", "/admin/import-leases/lease-1", ""); status != 200 {
		t.Fatalf("clear: %d", status)
	}
	if status, _ = f.admin("DELETE", "/admin/import-leases/lease-1", ""); status != 404 {
		t.Fatalf("clear again: %d", status)
	}
	if status, out := f.act(`{"action":"stop"}`); status != 202 {
		t.Fatalf("stop after the import: %d %s", status, out)
	}
}

func TestOperatorCanOverrideARunningImport(t *testing.T) {
	f := importFixture(t, "start")
	if status, out := f.act(`{"action":"stop","override_import":true}`); status != 202 {
		t.Fatalf("override: %d %s", status, out)
	}
}

// Nothing runs on a stopped node, so an import elsewhere does not keep its model from starting.
func TestImportDoesNotBlockAStoppedNode(t *testing.T) {
	f := importFixture(t, "stop")
	if status, out := f.act(`{"action":"stop"}`); status != 202 {
		t.Fatalf("stopped node: %d %s", status, out)
	}
}
