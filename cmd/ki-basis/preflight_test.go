package main

import (
	"context"
	"runtime"
	"testing"
)

func checkState(o setupInspection, id string) string {
	for _, c := range o.Checks {
		if c.ID == id {
			return c.State
		}
	}
	return ""
}

func TestInspectSetupEmptyBinaryAutoDownloads(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("no pinned runtime on this platform")
	}
	settings := agentSettings{Engine: "http://127.0.0.1:0", Models: t.TempDir()}
	out := inspectSetup(context.Background(), settings, nil, true)
	if got := checkState(out, "runtime"); got != "warning" {
		t.Fatalf("runtime state = %q, want warning", got)
	}
	if !out.Ready {
		t.Fatalf("setup not ready: %+v", out.Checks)
	}
}

func TestCheckAutoRuntimeUnsupported(t *testing.T) {
	out := setupInspection{Ready: true}
	out.checkAutoRuntime("linux", "riscv64")
	if checkState(out, "runtime") != "error" || out.Ready {
		t.Fatalf("unsupported platform must be an error: %+v", out)
	}
}
