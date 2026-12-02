package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGPUGroupHelpers(t *testing.T) {
	t.Parallel()
	if got := existingGroups([]string{"ki-basis-no-such-group"}); len(got) != 0 {
		t.Fatalf("unknown group reported as existing: %v", got)
	}
	if err := writeGPUGroupDropIn(roleZentrale, []string{"video"}); err != nil {
		t.Fatalf("zentrale must be a no-op: %v", err)
	}
}

func TestRemoveDropInTolereratesMissingFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "10-gpu-groups.conf")
	if err := removeDropIn(path); err != nil {
		t.Fatalf("missing drop-in must not fail: %v", err)
	}
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeDropIn(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("drop-in must be removed")
	}
}
