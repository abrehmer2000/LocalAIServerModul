package agent

import "testing"

// testdata/v84cc728/state.json has the on-disk shape written by the previous release
// (gateway, identity{node,certificate,ca}, private_key) with long-lived test certificates.
// A current agent must keep working after an in-place upgrade without re-joining.
func TestLoadStateWrittenByPreviousRelease(t *testing.T) {
	s, err := Load("testdata/v84cc728/state.json")
	if err != nil {
		t.Fatalf("old state file rejected: %v", err)
	}
	if s.Gateway != "https://127.0.0.1:8443" || s.Identity.Node.ID != "legacy-01" || s.Identity.Node.Capacity != 1 || s.PrivateKey == "" {
		t.Fatalf("state fields changed: %+v", s.Identity.Node)
	}
}
