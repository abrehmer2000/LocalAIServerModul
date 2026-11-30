//go:build !windows

package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An update that fails after KI-Basis was stopped, but before anything was
// replaced, must start the installed version again.
func TestRecoverStartsThePreviousVersionAfterAnEarlyFailure(t *testing.T) {
	l := testLayout(t)
	marker := filepath.Join(t.TempDir(), "started")
	launcherScript := "#!/bin/sh\ntouch '" + marker + "'\n"
	if err := os.MkdirAll(l.ProgramDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ProgramDir, "ki-basis-launcher"), []byte(launcherScript), 0o755); err != nil {
		t.Fatal(err)
	}
	s := NewInstallation(Config{Target: l})
	s.wasRunning = true
	err := s.recover(context.Background(), errors.New("backup failed"))

	var hint interface{ UserHint() string }
	if !errors.As(err, &hint) {
		t.Fatalf("result %v carries no hint for the user", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the previous version was not started again")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
