package agent

import (
	"context"
	"os"
	"testing"

	"localaiserver/internal/management"
)

// TestRealRuntimeDownload fetches the pinned CPU runtime of this platform from GitHub through ensureRuntime. It is
// skipped unless KIB_REAL_RUNTIME_DIR names a scratch directory; KIB_REAL_RUNTIME_PRINT=1 logs the binary path.
func TestRealRuntimeDownload(t *testing.T) {
	dir := os.Getenv("KIB_REAL_RUNTIME_DIR")
	if dir == "" {
		t.Skip("KIB_REAL_RUNTIME_DIR not set")
	}
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", "alias", 0, WithRuntimeDir(dir),
		withDetect(func() Hardware { return Hardware{Backend: "cpu"} }))
	defer m.Close()
	m.report.Generation = "real"
	if !m.ensureRuntime(context.Background(), management.Plan{Generation: "real"}) {
		t.Fatalf("download failed: %+v", m.Report())
	}
	t.Logf("runtime binary: %s", m.binary)
}
