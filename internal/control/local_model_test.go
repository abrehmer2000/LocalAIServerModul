package control_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
	"localaiserver/internal/management"
)

// minimalGGUF is a header-only GGUF v3 file the bounded reader accepts.
func minimalGGUF(t *testing.T) (path, sum string) {
	t.Helper()
	b := []byte("GGUF")
	b = binary.LittleEndian.AppendUint32(b, 3)
	b = binary.LittleEndian.AppendUint64(b, 0) // tensors
	b = binary.LittleEndian.AppendUint64(b, 1) // metadata entries
	for _, text := range []string{"general.architecture"} {
		b = binary.LittleEndian.AppendUint64(b, uint64(len(text)))
		b = append(b, text...)
	}
	b = binary.LittleEndian.AppendUint32(b, 8) // string value
	b = binary.LittleEndian.AppendUint64(b, 5)
	b = append(b, "llama"...)
	path = filepath.Join(t.TempDir(), "tiny.gguf")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(b)
	return path, hex.EncodeToString(h[:])
}

// A local file is pinned only after the operator approves its exact hash, without any Hugging Face access.
func TestLocalGGUFPinnedOnlyAfterApprovalWithoutHuggingFace(t *testing.T) {
	f := adminFixture(t)
	control.SetResolverForTest(f.control, func(context.Context, *http.Client, string) (management.Model, error) {
		t.Error("Hugging Face resolver must not run for a local model")
		return management.Model{}, errors.New("catalog_unreachable")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path, sum := minimalGGUF(t)
	_, state := f.enrollOutbound("local-1", "local-gguf")
	runner, err := agent.New(state, "http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	runner.Manager = agent.NewModelManager(t.TempDir(), "", "http://127.0.0.1:1", "local-gguf", 1)
	defer runner.Manager.Close()
	runner.Manager.ExistingModel = path
	done := make(chan struct{})
	go func() { defer close(done); runner.RunOutbound(ctx, func(error) {}) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, func() bool {
		if runner.Manager.Report().LocalSHA256 != sum {
			return false
		}
		_ = runner.Heartbeat(ctx, true)
		_, data := f.admin("GET", "/admin/overview", "")
		return strings.Contains(string(data), sum)
	})
	act := func(body string) (int, string) {
		status, data := f.admin("POST", "/admin/nodes/local-1/action", body)
		return status, string(data)
	}
	if status, data := act(`{"action":"download"}`); status != 409 || !strings.Contains(data, "local_model_approval_required") {
		t.Fatalf("unapproved: %d %s", status, data)
	}
	if status, data := act(`{"action":"download","approve_sha256":"` + strings.Repeat("0", 64) + `"}`); status != 409 {
		t.Fatalf("wrong hash approved: %d %s", status, data)
	}
	if status, data := act(`{"action":"download","approve_sha256":"` + sum + `"}`); status != 202 {
		t.Fatalf("approved: %d %s", status, data)
	}
	waitFor(t, func() bool {
		_ = runner.Heartbeat(ctx, true)
		r := runner.Manager.Report()
		t.Log(r.State, r.Error)
		return r.State == management.StateDownloaded
	})
	_, audit := f.admin("GET", "/admin/audit", "")
	if !strings.Contains(string(audit), "model.local_approved") || !strings.Contains(string(audit), `"outcome":"local"`) {
		t.Fatalf("approval not audited: %s", audit)
	}
}

// Small models measure a context below the operator override minimum; the report must still be accepted.
func TestReportAcceptsSmallMeasuredContext(t *testing.T) {
	r := management.Report{State: management.StateRunning, Slots: 1, CtxPerSlot: 256, Backend: "cpu", EngineVersion: "b1-779b413"}
	if !control.ValidReportForTest(r) {
		t.Fatal("measured ctx_per_slot 256 rejected")
	}
	r.LocalSHA256 = "xyz"
	if control.ValidReportForTest(r) {
		t.Fatal("malformed local hash accepted")
	}
}
