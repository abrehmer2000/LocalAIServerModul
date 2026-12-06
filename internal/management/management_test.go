package management

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidStateAndError(t *testing.T) {
	for _, s := range []string{
		"",
		StateIdle,
		StateExternal,
		StateDownloading,
		StateVerifying,
		StateDownloaded,
		StateStarting,
		StateRunning,
		StateStopped,
		StateError,
		StateRuntimeDownloading,
	} {
		if !ValidState(s) {
			t.Errorf("state %q rejected", s)
		}
	}
	for _, s := range []string{"Running", "crashed", "idle "} {
		if ValidState(s) {
			t.Errorf("state %q accepted", s)
		}
	}
	for _, c := range []string{
		"",
		ErrDownloadFailed,
		ErrDownloadStalled,
		ErrDiskFull,
		ErrHashMismatch,
		ErrEngineMissing,
		ErrEngineFailed,
		ErrEngineTooOld,
		ErrEngineOutOfMemory,
		ErrModelLoadFailed,
		ErrExternalEngineRunning,
		ErrInvalidModel,
		ErrHubModelsDisabled,
		ErrModelNotDownloaded,
		ErrRuntimeUnsupported,
		ErrRuntimeDownloadFailed,
		ErrRuntimeHashMismatch,
	} {
		if !ValidError(c) {
			t.Errorf("error %q rejected", c)
		}
	}
	if ValidError("segfault: 0xdeadbeef") || ValidBackend("tpu") || !ValidBackend("") || !ValidBackend(BackendMetal) {
		t.Error("validation sets wrong")
	}
}

// The wire format predates this package layout: old field names must keep decoding and encoding.
func TestProtocolWireCompatibility(t *testing.T) {
	old := `{"report":{"os":"linux","arch":"amd64","cpus":4,"state":"running","generation":"g","slots":2,"ctx_per_slot":4096,"backend":` +
		`"cpu","engine_version":"b1","ram_bytes":5,"constrained":true,"instances":1},"ready":true}`
	var h Heartbeat
	if err := json.Unmarshal([]byte(old), &h); err != nil || h.Report == nil || !h.Ready ||
		h.Report.CtxPerSlot != 4096 || h.Report.EngineVersion != "b1" || h.Report.RAMBytes != 5 || !h.Report.Constrained {
		t.Fatalf("heartbeat decode: %+v %v", h, err)
	}
	var resp HeartbeatResponse
	if err := json.Unmarshal(
		[]byte(`{"lease_seconds":20,"plan":{"generation":"g","action":"start","model":{"id":"m","repository":"r","filename":"f","commit":`+
			`"c","sha256":"s","size":1},"gpu":"cpu","slots":2,"ctx_per_slot":4096}}`),
		&resp,
	); err != nil || resp.Lease != 20 || resp.Plan == nil || resp.Plan.CtxPerSlot != 4096 {
		t.Fatalf("response decode: %+v %v", resp, err)
	}
	var id Identity
	if err := json.Unmarshal(
		[]byte(`{"node":{"id":"n1"},"certificate":"c","ca":"a"}`),
		&id,
	); err != nil || id.Node.ID != "n1" || id.Certificate != "c" || id.CA != "a" {
		t.Fatalf("identity decode: %+v %v", id, err)
	}
	b, _ := json.Marshal(JoinRequest{Token: "t", CSR: "c"})
	if string(b) != `{"token":"t","csr":"c"}` {
		t.Fatalf("join: %s", b)
	}
	b, _ = json.Marshal(Heartbeat{Ready: true})
	if string(b) != `{"ready":true}` {
		t.Fatalf("heartbeat: %s", b)
	}
	b, _ = json.Marshal(HeartbeatResponse{Lease: 20})
	if string(b) != `{"lease_seconds":20}` {
		t.Fatalf("response: %s", b)
	}
	b, _ = json.Marshal(Report{State: StateIdle})
	if strings.Contains(string(b), "tps") {
		t.Fatalf("removed fields reappeared: %s", b)
	}
}
