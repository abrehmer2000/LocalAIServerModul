package control

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"localaiserver/internal/management"
)

// Rolling upgrade order is Zentrale first, then agents (see UPGRADE.md). A current Zentrale
// must accept the heartbeat of a previous-release agent, which sends a report without the
// newer fields. The reverse is NOT supported: control decodes with DisallowUnknownFields, so a
// new agent that sends new report fields to an old Zentrale is rejected with 400.
func TestPreviousReleaseHeartbeatAccepted(t *testing.T) {
	b, err := os.ReadFile("testdata/v84cc728/heartbeat.json")
	if err != nil {
		t.Fatal(err)
	}
	var h management.Heartbeat
	r := httptest.NewRequest("POST", "/internal/heartbeat", strings.NewReader(string(b)))
	if err = decode(httptest.NewRecorder(), r, &h); err != nil {
		t.Fatalf("old heartbeat rejected by decoder: %v", err)
	}
	if !h.Ready || h.Report == nil || h.Report.State != management.StateRunning || h.Report.CPUs != 16 || h.Report.Generation != "gen-1" {
		t.Fatalf("decoded wrongly: %+v", h)
	}
	if !validReport(*h.Report) {
		t.Fatalf("old report fails current validation: %+v", *h.Report)
	}
}

func TestUnknownHeartbeatFieldsRejected(t *testing.T) {
	var h management.Heartbeat
	r := httptest.NewRequest("POST", "/internal/heartbeat", strings.NewReader(`{"ready":true,"report":{"state":"idle","from_the_future":1}}`))
	if decode(httptest.NewRecorder(), r, &h) == nil {
		t.Fatal("unknown report field must be rejected (this is why Zentrale is upgraded before agents)")
	}
}
