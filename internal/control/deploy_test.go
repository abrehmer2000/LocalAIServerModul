package control_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
	if json.Unmarshal(data, &st) != nil || len(st.Servers) != 1 || st.Servers[0].State != "waiting_for_agent" ||
		st.Servers[0].Device != "dep-1" {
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

func TestDeployStartsEmptyPlanThenReportsPlanned(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	f.enrollOutbound("dep-hub", hubAlias)
	status, out := f.deploy(hubAlias, "")
	plan, _ := out["plan"].(map[string]any)
	if status != 202 || out["status"] != "starting" || plan["action"] != "start" {
		t.Fatalf("start: %d %v", status, out)
	}
	if status, out = f.deploy(hubAlias, ""); status != 200 || out["status"] != "planned" {
		t.Fatalf("second call: %d %v", status, out)
	}
	control.SetReportForTest(f.control, "dep-hub", management.Report{State: management.StateDownloading, Downloaded: 5, Total: 10,
		Generation: plan["generation"].(string)})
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

// deployJoined deploys the library model to a fresh machine and lets its slot device join; it returns the slot's state file.
func (f *fixture) deployJoined(parentID string) (parent, slot string, grant management.SlotGrant, out map[string]any) {
	f.t.Helper()
	parent = f.enrollWithCapacity(parentID, 1)
	f.capable(parent)
	status, out := f.deploy(hubAlias, `{"device":"`+parentID+`"}`)
	if status != 202 {
		f.t.Fatalf("deploy: %d %v", status, out)
	}
	grant = f.beat(parent, management.Heartbeat{}).SlotGrants[0]
	slot = filepath.Join(f.dir, parentID+"-slot.json")
	if err := f.joinSlot(parent, grant.Token, slot); err != nil {
		f.t.Fatal(err)
	}
	return parent, slot, grant, out
}

func (f *fixture) waitPlan(slot string) *management.Plan {
	f.t.Helper()
	for range 100 {
		if p := f.beat(slot, management.Heartbeat{}).Plan; p != nil {
			return p
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

func TestDeployedSlotStartsByItselfOnceAndStatusFollows(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	parent, slot, grant, _ := f.deployJoined("auto-1")
	_ = parent
	p := f.waitPlan(slot)
	if p == nil || p.Action != "start" || p.Model.ID != hubAlias || !p.OnDemand {
		t.Fatalf("no automatic start plan: %+v", p)
	}
	for range 3 { // further heartbeats and deploy calls never start it again
		f.deploy(hubAlias, `{"device":"auto-1"}`)
		if again := f.beat(slot, management.Heartbeat{}).Plan; again == nil || again.Generation != p.Generation {
			t.Fatalf("started twice: %+v", again)
		}
	}
	if len(control.SlotStartsForTest(f.control)) != 0 {
		t.Fatalf("start not consumed: %v", control.SlotStartsForTest(f.control))
	}
	f.beat(slot, management.Heartbeat{Report: &management.Report{State: management.StateDownloading, Downloaded: 1, Total: 4,
		Generation: p.Generation}})
	_, data := f.admin("GET", "/admin/models/"+hubAlias+"/status", "")
	if !strings.Contains(string(data), grant.NodeID) || !strings.Contains(string(data), `"state":"downloading"`) {
		t.Fatalf("status: %s", data)
	}
}

func TestPendingStartIsForgottenWithDiscardAndRevoke(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	_, _, grant, _ := f.deployJoined("auto-2")
	if _, ok := control.SlotStartsForTest(f.control)[grant.NodeID]; !ok {
		t.Fatal("start not stored with the grant")
	}
	if status, _ := f.admin("POST", "/admin/slot-grants/"+grant.NodeID+"/discard", ""); status != 200 {
		t.Fatalf("discard: %d", status)
	}
	if len(control.SlotStartsForTest(f.control)) != 0 {
		t.Fatal("start survived the discard")
	}
	// A revoked slot device loses it as well.
	parent := f.enrollWithCapacity("auto-3", 1)
	f.capable(parent)
	if status, out := f.deploy("gemma-4-e2b", `{"device":"auto-3"}`); status != 202 || len(control.SlotStartsForTest(f.control)) != 1 {
		t.Fatalf("deploy: %d %v", status, out)
	}
	g := f.beat(parent, management.Heartbeat{}).SlotGrants[0]
	if err := f.joinSlot(parent, g.Token, filepath.Join(f.dir, "auto-3-slot.json")); err != nil {
		t.Fatal(err)
	}
	id := g.NodeID
	if status, _ := f.admin("POST", "/admin/nodes/"+id+"/revoke", ""); status != 200 || len(control.SlotStartsForTest(f.control)) != 0 {
		t.Fatalf("revoke: %d %v", status, control.SlotStartsForTest(f.control))
	}
}

func (f *fixture) modelStatus(alias string) string {
	f.t.Helper()
	_, data := f.admin("GET", "/admin/models/"+alias+"/status", "")
	return string(data)
}

func TestDeployRestartsNodeWhoseLastReportFailed(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	f.enrollOutbound("dep-fail", hubAlias)
	_, out := f.deploy(hubAlias, "")
	first := out["plan"].(map[string]any)["generation"].(string)
	control.SetReportForTest(f.control, "dep-fail", management.Report{State: management.StateError, Error: "boom", Generation: first})
	if !strings.Contains(f.modelStatus(hubAlias), `"state":"error"`) {
		t.Fatalf("failure not shown: %s", f.modelStatus(hubAlias))
	}
	status, out := f.deploy(hubAlias, "")
	again, _ := out["plan"].(map[string]any)
	if status != 202 || out["status"] != "starting" || again["generation"] == first {
		t.Fatalf("failed node not restarted: %d %v", status, out)
	}
	// The old error belongs to the old plan: it is no news until the agent reports under the new generation.
	if st := f.modelStatus(hubAlias); strings.Contains(st, `"state":"error"`) || !strings.Contains(st, `"state":"starting"`) {
		t.Fatalf("stale report shown: %s", st)
	}
	if status, out = f.deploy(hubAlias, ""); status != 200 || out["status"] != "planned" {
		t.Fatalf("stale error restarted again: %d %v", status, out)
	}
}

func TestRefusedAutoStartShowsAsErrorUntilNextDeploy(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	f.approveHub()
	_, slot, grant, _ := f.deployJoined("auto-err")
	f.beat(slot, management.Heartbeat{Report: &management.Report{State: management.StateIdle, NoHubModels: true}})
	var st string
	for range 100 {
		if st = f.modelStatus(hubAlias); strings.Contains(st, `"error":"hub_models_disabled"`) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(st, `"state":"error"`) || !strings.Contains(st, `"error":"hub_models_disabled"`) {
		t.Fatalf("refusal not shown: %s", st)
	}
	if _, ok := control.SlotStartsForTest(f.control)[grant.NodeID]; !ok {
		t.Fatal("refused start was dropped")
	}
	f.beat(slot, management.Heartbeat{Report: &management.Report{State: management.StateIdle}})
	if p := f.beat(slot, management.Heartbeat{}).Plan; p != nil {
		t.Fatalf("refused start tried again by itself: %+v", p)
	}
	if status, out := f.deploy(hubAlias, `{"device":"auto-err"}`); status != 202 || out["status"] != "starting" {
		t.Fatalf("deploy after refusal: %d %v", status, out)
	}
	if st = f.modelStatus(hubAlias); strings.Contains(st, `"state":"error"`) {
		t.Fatalf("error survived the new deploy: %s", st)
	}
}

func TestDeployRetriesFailedSlotGrantOnce(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("dep-grant", 1)
	f.capable(parent)
	_, out := f.deploy("gemma-4-e2b", "")
	old := out["node_id"].(string)
	f.beat(parent, management.Heartbeat{SlotAcks: []management.SlotAck{{NodeID: old, ErrorCode: management.SlotErrorJoin}}})
	status, out := f.deploy("gemma-4-e2b", "")
	if status != 202 || out["status"] != "waiting_for_agent" || out["node_id"] == old || out["slot"] != float64(2) {
		t.Fatalf("failed grant not issued again: %d %v", status, out)
	}
	if st := f.modelStatus("gemma-4-e2b"); strings.Contains(st, `"state":"error"`) || strings.Contains(st, old) {
		t.Fatalf("status: %s", st)
	}
}
