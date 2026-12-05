package main

import (
	"slices"
	"testing"
)

func TestSetupRoutesAreStable(t *testing.T) {
	t.Parallel()
	want := []string{
		"GET /setup/backup", "GET /setup/status",
		"POST /setup/autostart", "POST /setup/check", "POST /setup/connect", "POST /setup/embedding", "POST /setup/embedding/disconnect",
		"POST /setup/pick-file",
		"POST /setup/quit", "POST /setup/restore", "POST /setup/restore-central", "POST /setup/runtime",
		"POST /setup/session", "POST /setup/settings", "POST /setup/ssh/check", "POST /setup/ssh/install",
		"POST /setup/ssh/unlock", "POST /setup/tunnel", "POST /setup/tunnel/disconnect", "POST /setup/tunnel/reconnect",
	}
	routes := (&localAgent{}).routes()
	var got []string
	for _, r := range routes {
		got = append(got, r.pattern)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("routes changed:\n got %v\nwant %v", got, want)
	}
	if _, protected := buildAPI(routes); len(protected) != len(want) {
		t.Fatalf("protected paths = %d, want %d", len(protected), len(want))
	}
}
