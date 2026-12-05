package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"localaiserver/internal/management"
	"localaiserver/internal/runtimes"
)

func withAllowlist(l runtimes.Allowlist) Option { return func(m *ModelManager) { m.rt.list = &l } }

// fakeRuntimeArchive packs a shell script that prints a b-number version like llama-server does.
func fakeRuntimeArchive(t *testing.T) []byte {
	t.Helper()
	script := []byte("#!/bin/sh\necho 'version: 12900 (abc1234)' >&2\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	header := &tar.Header{Name: "llama-b12900/llama-server", Mode: 0755, Size: int64(len(script)), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	tw.Write(script)
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

type runtimeFixture struct {
	m        *ModelManager
	entry    runtimes.Entry
	hits     *atomic.Int32
	runtimes string
}

func newRuntimeFixture(t *testing.T, mutate func(*runtimes.Entry), binary string) runtimeFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script runtime")
	}
	data := fakeRuntimeArchive(t)
	sum := sha256.Sum256(data)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	entry := runtimes.Entry{
		ID: "test-runtime", Version: "b12900", OS: runtime.GOOS, Arch: runtime.GOARCH, Backend: "cpu", Binary: "llama-server",
		Archive: runtimes.Archive{URL: srv.URL + "/rt.tar.gz", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])},
	}
	if mutate != nil {
		mutate(&entry)
	}
	root := t.TempDir()
	rtDir := filepath.Join(root, "runtimes")
	m := NewModelManager(filepath.Join(root, "models"), binary, "http://127.0.0.1:8082", "alias", 0,
		WithRuntimeDir(rtDir), withAllowlist(runtimes.Allowlist{Entries: []runtimes.Entry{entry}}),
		withDetect(func() Hardware { return Hardware{Backend: "cpu"} }), withPolicy(func(p *policy) { *p = fastPolicy() }))
	t.Cleanup(m.Close)
	m.report.Generation = "g"
	return runtimeFixture{m: m, entry: entry, hits: &hits, runtimes: rtDir}
}

func TestEnsureRuntimeDownloadsAndActivates(t *testing.T) {
	f := newRuntimeFixture(t, nil, "")
	if !f.m.ensureRuntime(context.Background(), management.Plan{Generation: "g"}) {
		t.Fatalf("not activated: %+v", f.m.Report())
	}
	want := filepath.Join(f.runtimes, "test-runtime", "files", "llama-b12900", "llama-server")
	if f.m.binary != want {
		t.Fatalf("binary = %q, want %q", f.m.binary, want)
	}
	if mode, backend, version := f.m.RuntimeSource(); mode != "auto" || backend != "cpu" || version != "b12900" {
		t.Fatalf("source = %s %s %s", mode, backend, version)
	}
	// Second start reuses the verified copy without another download.
	f.m.binary = ""
	if !f.m.ensureRuntime(context.Background(), management.Plan{Generation: "g"}) || f.hits.Load() != 1 || f.m.binary != want {
		t.Fatalf("not reused: hits=%d binary=%q", f.hits.Load(), f.m.binary)
	}
	if entries, _ := os.ReadDir(f.runtimes); len(entries) != 1 {
		t.Fatalf("stage directories left behind: %d entries", len(entries))
	}
}

func TestEnsureRuntimeHashMismatchActivatesNothing(t *testing.T) {
	f := newRuntimeFixture(t, func(e *runtimes.Entry) { e.SHA256 = hex.EncodeToString(make([]byte, 32)) }, "")
	if f.m.ensureRuntime(context.Background(), management.Plan{Generation: "g"}) {
		t.Fatal("tampered runtime accepted")
	}
	if r := f.m.Report(); r.State != management.StateError || r.Error != management.ErrRuntimeHashMismatch {
		t.Fatalf("report = %+v", r)
	}
	if f.m.binary != "" {
		t.Fatalf("binary activated: %q", f.m.binary)
	}
	if entries, _ := os.ReadDir(f.runtimes); len(entries) != 0 {
		t.Fatalf("files left behind: %d", len(entries))
	}
}

func TestEnsureRuntimeNeverReplacesOperatorBinary(t *testing.T) {
	operator := filepath.Join(t.TempDir(), "llama-server")
	f := newRuntimeFixture(t, nil, operator)
	if !f.m.ensureRuntime(context.Background(), management.Plan{Generation: "g"}) {
		t.Fatal("operator binary rejected")
	}
	if f.m.binary != operator || f.hits.Load() != 0 {
		t.Fatalf("binary = %q, hits = %d", f.m.binary, f.hits.Load())
	}
	if mode, _, _ := f.m.RuntimeSource(); mode != "manual" {
		t.Fatalf("mode = %q", mode)
	}
}

func TestEnsureRuntimeUnsupportedPlatformReportsCode(t *testing.T) {
	f := newRuntimeFixture(t, func(e *runtimes.Entry) { e.OS = "plan9" }, "")
	if f.m.ensureRuntime(context.Background(), management.Plan{Generation: "g"}) {
		t.Fatal("unsupported platform accepted")
	}
	if r := f.m.Report(); r.Error != management.ErrRuntimeUnsupported || f.hits.Load() != 0 {
		t.Fatalf("report = %+v, hits = %d", r, f.hits.Load())
	}
}

func TestEnsureRuntimeDisabledWithoutRuntimeDir(t *testing.T) {
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", "alias", 0, withDetect(func() Hardware { return Hardware{} }))
	defer m.Close()
	if !m.ensureRuntime(context.Background(), management.Plan{Generation: "g"}) || m.binary != "" {
		t.Fatal("download attempted without runtime dir")
	}
}

func TestPruneRuntimesKeepsActiveAndNewest(t *testing.T) {
	f := newRuntimeFixture(t, nil, "")
	now := time.Now()
	for i, name := range []string{"old1", "old2", "old3", "active"} {
		dir := filepath.Join(f.runtimes, name)
		os.MkdirAll(dir, 0700)
		os.Chtimes(dir, now.Add(-time.Duration(10-i)*time.Hour), now.Add(-time.Duration(10-i)*time.Hour))
	}
	f.m.pruneRuntimes("active")
	entries, _ := os.ReadDir(f.runtimes)
	got := map[string]bool{}
	for _, e := range entries {
		got[e.Name()] = true
	}
	if len(got) != 2 || !got["active"] || !got["old3"] {
		t.Fatalf("kept %v", got)
	}
}

func TestActivateRuntimeConcurrentKeepsCompletedTarget(t *testing.T) {
	f := newRuntimeFixture(t, nil, "")
	const workers = 4
	paths := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			paths[i], errs[i] = f.m.activateRuntime(context.Background(), "g", f.entry)
		}()
	}
	wg.Wait()
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if _, err := os.Stat(paths[i]); err != nil {
			t.Fatalf("worker %d: runtime missing: %v", i, err)
		}
	}
}
