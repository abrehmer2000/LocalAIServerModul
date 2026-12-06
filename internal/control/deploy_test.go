package control_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"localaiserver/internal/catalog"
	"localaiserver/internal/control"
	"localaiserver/internal/management"
)

const hubAlias = "tiny-gguf-q4_0"

func (f *fixture) deploy(alias, body string) (int, map[string]any) {
	f.t.Helper()
	status, data := f.admin("POST", "/admin/models/"+alias+"/deploy", body)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return status, out
}

func (f *fixture) approveHub() {
	f.t.Helper()
	control.SetHubBaseForTest(f.control, fakeHub(f.t).URL)
	if status, data := f.admin("POST", "/admin/hub/approve", approveBody(false)); status != 201 {
		f.t.Fatalf("approve: %d %s", status, data)
	}
}

func TestDeployWithoutDeviceNeedsExactlyOneMachine(t *testing.T) {
	f := adminFixture(t)
	if status, out := f.deploy("gemma-4-e2b", ""); status != 409 || out["error"] != "no_device" {
		t.Fatalf("no machine: %d %v", status, out)
	}
	one := f.enrollWithCapacity("dep-a", 1)
	f.capable(one)
	two := f.enrollWithCapacity("dep-b", 1)
	f.capable(two)
	status, out := f.deploy("gemma-4-e2b", "")
	devices, _ := out["devices"].([]any)
	if status != 409 || out["error"] != "device_required" || len(devices) != 2 {
		t.Fatalf("two machines: %d %v", status, out)
	}
	if status, out = f.deploy("gemma-4-e2b", `{"device":"dep-b"}`); status != 202 || out["device"] != "dep-b" {
		t.Fatalf("named machine: %d %v", status, out)
	}
	if status, _ = f.deploy("gemma-4-e2b", `{"device":"nope"}`); status != 404 {
		t.Fatalf("unknown machine: %d", status)
	}
	if status, _ = f.deploy("unbekannt", `{"device":"dep-b"}`); status != 404 {
		t.Fatalf("unknown model: %d", status)
	}
}

func TestDeployAddsSlotOnDemandAndIsRepeatable(t *testing.T) {
	f := adminFixture(t)
	state := f.enrollWithCapacity("dep-1", 1)
	f.capable(state)
	status, out := f.deploy("gemma-4-e2b", "")
	if status != 202 || out["slot"] != float64(2) || out["on_demand"] != true || out["device"] != "dep-1" ||
		out["status_path"] != "/admin/models/gemma-4-e2b/status" {
		t.Fatalf("deploy: %d %v", status, out)
	}
	again, out2 := f.deploy("gemma-4-e2b", "")
	if again != 202 || out2["node_id"] != out["node_id"] || out2["status"] != "waiting_for_agent" {
		t.Fatalf("repeat created another grant: %d %v", again, out2)
	}
	_, data := f.admin("GET", "/admin/models/gemma-4-e2b/status", "")
	var st struct {
		Servers []struct{ Device, NodeID, State string } `json:"servers"`
	}
	if json.Unmarshal(data, &st) != nil || len(st.Servers) != 1 || st.Servers[0].State != "pending" || st.Servers[0].Device != "dep-1" {
		t.Fatalf("status: %s", data)
	}
	// Local models need the file path of the machine, as in the add form.
	if status, _ = f.deploy("local-gguf", ""); status != 400 {
		t.Fatalf("local model without path: %d", status)
	}
}

func TestDeployNoFreeSlot(t *testing.T) {
	f := adminFixture(t)
	state := f.enrollWithCapacity("dep-full", 1)
	f.capable(state)
	f.addModel("dep-full", `{"model":"gemma-4-e2b"}`)
	f.addModel("dep-full", `{"model":"gemma-4-e4b"}`)
	if status, out := f.deploy("gemma-4-26b-a4b", ""); status != 409 || out["error"] != "no_free_slot" {
		t.Fatalf("full machine: %d %v", status, out)
	}
}

func TestDeployStartsEmptyPlanThenReportsReady(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	f.enrollOutbound("dep-hub", hubAlias)
	status, out := f.deploy(hubAlias, "")
	plan, _ := out["plan"].(map[string]any)
	if status != 202 || out["status"] != "starting" || plan["action"] != "start" {
		t.Fatalf("start: %d %v", status, out)
	}
	if status, out = f.deploy(hubAlias, ""); status != 200 || out["status"] != "ready" {
		t.Fatalf("second call: %d %v", status, out)
	}
	control.SetReportForTest(f.control, "dep-hub", management.Report{State: management.StateDownloading, Downloaded: 5, Total: 10})
	_, data := f.admin("GET", "/admin/models/"+hubAlias+"/status", "")
	if !strings.Contains(string(data), `"state":"downloading"`) || !strings.Contains(string(data), `"downloaded":5`) ||
		!strings.Contains(string(data), `"total":10`) {
		t.Fatalf("status: %s", data)
	}
}

func TestDeployRespectsServersThatRefuseLibraryModels(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	state := f.enrollWithCapacity("dep-closed", 1)
	f.capable(state)
	control.SetReportForTest(f.control, "dep-closed", management.Report{NoHubModels: true, SlotGrants: true})
	if status, out := f.deploy(hubAlias, ""); status != 409 || out["error"] != "hub_models_disabled" {
		t.Fatalf("deploy: %d %v", status, out)
	}
}

// A library entry skipped at start lives only in the database; it must stay removable.
func TestHubRemoveDatabaseOnlyEntry(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	catalog.SetHub(nil) // as after a start that skipped the entry
	if status, data := f.admin("DELETE", "/admin/hub/"+hubAlias, ""); status != 200 {
		t.Fatalf("remove: %d %s", status, data)
	}
	if control.PinnedForTest(f.control, hubAlias) {
		t.Fatal("pin survived")
	}
	if status, _ := f.admin("DELETE", "/admin/hub/"+hubAlias, ""); status != 404 {
		t.Fatalf("second remove: %d", status)
	}
	if _, data := f.admin("GET", "/admin/audit", ""); !strings.Contains(string(data), "model.hub_removed") {
		t.Fatalf("no audit: %s", data)
	}
	if status, data := f.admin("POST", "/admin/hub/approve", approveBody(false)); status != 201 {
		t.Fatalf("alias still blocked: %d %s", status, data)
	}
}

// Removing a library model while it is being deployed never leaves a grant for a model that is gone.
func TestHubRemoveDuringDeploy(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	state := f.enrollWithCapacity("dep-race", 1)
	f.capable(state)
	for i := range 12 {
		f.approveHub()
		var wg sync.WaitGroup
		var removed, deployed int
		wg.Add(2)
		go func() { defer wg.Done(); removed, _ = f.admin("DELETE", "/admin/hub/"+hubAlias, "") }()
		go func() { defer wg.Done(); deployed, _ = f.deploy(hubAlias, "") }()
		wg.Wait()
		if removed == 200 && deployed == 202 {
			t.Fatalf("round %d: removed and deployed", i)
		}
		if removed == 409 && deployed != 202 {
			t.Fatalf("round %d: neither removed nor deployed: %d %d", i, removed, deployed)
		}
		if removed != 200 { // clean up for the next round
			_, out := f.deploy(hubAlias, "")
			f.admin("POST", "/admin/slot-grants/"+out["node_id"].(string)+"/discard", "")
			f.admin("DELETE", "/admin/hub/"+hubAlias, "")
		}
	}
}
