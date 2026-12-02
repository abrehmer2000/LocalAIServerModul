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
	"strings"
	"testing"

	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/management"
	"localaiserver/internal/runtimes"
)

// markedRuntimeArchive packs a fake llama-server that appends marker to counter when it runs as an engine.
func markedRuntimeArchive(t *testing.T, marker, counter string) []byte {
	t.Helper()
	script := []byte("#!/bin/sh\necho 'version: 12900 (abc1234)' >&2\n" +
		"case \"$1\" in --version) exit 0;; esac\necho " + marker + " >> " + counter + "\nexec sleep 30\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	header := &tar.Header{Name: "llama-b12900/llama-server", Mode: 0755, Size: int64(len(script)), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(script); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestHardwareRestartReselectsRuntime(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux GPU runtimes select vulkan; fake engine is a shell script")
	}
	dir := t.TempDir()
	counter := filepath.Join(dir, "starts")
	archives := map[string][]byte{"cpu": markedRuntimeArchive(t, "cpu", counter), "vulkan": markedRuntimeArchive(t, "vulkan", counter)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archives[strings.Trim(r.URL.Path, "/")])
	}))
	defer srv.Close()
	var list runtimes.Allowlist
	for backend, data := range archives {
		sum := sha256.Sum256(data)
		list.Entries = append(list.Entries, runtimes.Entry{
			ID: "rt-" + backend, Version: "b12900", OS: runtime.GOOS, Arch: runtime.GOARCH, Backend: backend, Binary: "llama-server",
			Archive: runtimes.Archive{URL: srv.URL + "/" + backend, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])},
		})
	}
	body := []byte("fixture model")
	sum := sha256.Sum256(body)
	model := filepath.Join(dir, "m.gguf")
	if err := os.WriteFile(model, body, 0600); err != nil {
		t.Fatal(err)
	}
	cpu := Hardware{RAMBytes: 64 << 30, PhysicalCores: 8, Backend: engine.BackendCPU}
	gpu := Hardware{RAMBytes: 64 << 30, VRAMBytes: 24 << 30, GPU: "RTX 4090", PhysicalCores: 8, Backend: engine.BackendCUDA}
	cur := cpu
	m := NewModelManager(dir, "", "http://127.0.0.1:1", catalog.DefaultAlias, 0, WithRuntimeDir(filepath.Join(dir, "runtimes")),
		withAllowlist(list), withDetect(func() Hardware { return cur }))
	defer m.Close()
	m.ExistingModel = model
	m.modelCheck = func(string) error { return nil }
	m.report.Generation = "g"
	spec := management.Model{
		ID: catalog.DefaultAlias, Repository: catalog.Default().Repository, Filename: catalog.Default().Filename,
		Commit: strings.Repeat("a", 40), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.execute(ctx, management.Plan{Generation: "g", Action: "start", Model: spec, GPU: "auto"})
		close(done)
	}()
	started := func() string { b, _ := os.ReadFile(counter); return strings.Join(strings.Fields(string(b)), ",") }
	waitFor(t, func() bool { return started() == "cpu" })
	cur = gpu
	m.redetect()
	m.redetect() // second identical observation confirms the change
	waitFor(t, func() bool { return started() == "cpu,vulkan" })
	cancel()
	<-done
}
