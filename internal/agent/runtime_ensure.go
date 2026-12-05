package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"localaiserver/internal/engine"
	"localaiserver/internal/fetch"
	"localaiserver/internal/management"
	"localaiserver/internal/runtimes"
)

// keptRuntimes is how many downloaded runtime builds stay on disk (the active one plus one for rollback).
const keptRuntimes = 2

// markerFile is written last into a runtime directory; without it the directory is not trusted.
const markerFile = ".verified"

// runtimeConfig is the automatic runtime download setup; the zero value disables it.
type runtimeConfig struct {
	dir  string
	list *runtimes.Allowlist // nil: the embedded allowlist
}

// WithRuntimeDir enables automatic llama.cpp downloads below dir.
func WithRuntimeDir(dir string) Option { return func(m *ModelManager) { m.rt.dir = dir } }

// RuntimeSource describes where the engine binary comes from: "manual" (operator-provided), "auto" (downloaded)
// or "" (none yet), plus the backend and version of an automatic one.
func (m *ModelManager) RuntimeSource() (mode, backend, version string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.binary == "":
		return "", "", ""
	case !m.managedBinary(m.binary):
		return "manual", "", ""
	}
	return "auto", m.rtBackend, m.rtVersion
}

// managedBinary reports whether binary lies below the runtime directory (then the agent owns and may replace it).
func (m *ModelManager) managedBinary(binary string) bool {
	if m.rt.dir == "" {
		return false
	}
	rel, err := filepath.Rel(m.rt.dir, binary)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ensureRuntime makes a verified llama-server available before the engine starts. An operator-provided binary is never
// replaced. It reports false after failing the plan or when cancelled.
func (m *ModelManager) ensureRuntime(ctx context.Context, p management.Plan) bool {
	m.mu.Lock()
	binary, hw := m.binary, m.hw
	m.mu.Unlock()
	if m.rt.dir == "" || (binary != "" && !m.managedBinary(binary)) {
		return true
	}
	list := m.rt.list
	if list == nil {
		l, err := runtimes.Default()
		if err != nil {
			m.update(p.Generation, stateUpdate{State: management.StateError, Error: management.ErrRuntimeUnsupported})
			return false
		}
		list = &l
	}
	backend := hw.Backend
	if p.GPU == "cpu" {
		backend = engine.BackendCPU
	}
	entry, err := list.Select(runtime.GOOS, runtime.GOARCH, backend, gpuVendor(backend))
	if err != nil {
		slog.Warn("no pinned runtime for this platform", "os", runtime.GOOS, "arch", runtime.GOARCH, "backend", backend)
		m.update(p.Generation, stateUpdate{State: management.StateError, Error: management.ErrRuntimeUnsupported})
		return false
	}
	path, err := m.activateRuntime(ctx, p.Generation, entry)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("runtime preparation failed", "id", entry.ID, "code", runtimeCode(err))
			m.update(p.Generation, stateUpdate{State: management.StateError, Error: runtimeCode(err)})
		}
		return false
	}
	m.mu.Lock()
	m.binary, m.rtBackend, m.rtVersion = path, entry.Backend, entry.Version
	m.mu.Unlock()
	return true
}

// gpuVendor maps the detected backend to the GPU vendor Select expects.
func gpuVendor(backend string) string {
	switch backend {
	case engine.BackendCUDA:
		return "nvidia"
	case engine.BackendROCm:
		return "amd"
	case engine.BackendMetal:
		return "apple"
	}
	return ""
}

// runtimeCode maps a runtime preparation error to its report error code.
func runtimeCode(err error) string {
	switch {
	case errors.Is(err, fetch.ErrHashMismatch):
		return management.ErrRuntimeHashMismatch
	case errors.Is(err, fetch.ErrDiskFull):
		return management.ErrDiskFull
	}
	return management.ErrRuntimeDownloadFailed
}

// activateRuntime returns the binary of entry, downloading it first unless a verified copy is already on disk.
func (m *ModelManager) activateRuntime(ctx context.Context, gen string, entry runtimes.Entry) (string, error) {
	target := filepath.Join(m.rt.dir, entry.ID)
	if binary, ok := verifiedRuntime(target, entry); ok {
		return binary, nil
	}
	if err := os.MkdirAll(m.rt.dir, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(m.rt.dir, ".stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	binary, err := m.downloadRuntime(ctx, gen, entry, stage)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(stage, binary)
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(stage, markerFile), []byte(entry.SHA256+"\n"+filepath.ToSlash(rel)+"\n"), 0600); err != nil {
		return "", err
	}
	// Never delete a target the other manager has completed meanwhile.
	installMu.Lock()
	defer installMu.Unlock()
	if binary, ok := verifiedRuntime(target, entry); ok {
		return binary, nil
	}
	if err = os.RemoveAll(target); err != nil { // only an incomplete or foreign directory is left here
		return "", err
	}
	if err = os.Rename(stage, target); err != nil {
		if binary, ok := verifiedRuntime(target, entry); ok { // the other manager won the race
			return binary, nil
		}
		return "", err
	}
	m.pruneRuntimes(entry.ID)
	return filepath.Join(target, rel), nil
}

// installMu serializes the check-then-replace step: the chat and embedding managers run in one process and share
// runtimes/, and without it one could RemoveAll a target the other has just verified and returned.
var installMu sync.Mutex

// verifiedRuntime returns the binary of an earlier complete download of entry.
func verifiedRuntime(target string, entry runtimes.Entry) (string, bool) {
	data, err := os.ReadFile(filepath.Join(target, markerFile))
	if err != nil {
		return "", false
	}
	sum, rel, _ := strings.Cut(strings.TrimSpace(string(data)), "\n")
	binary := filepath.Join(target, filepath.FromSlash(rel))
	if sum != entry.SHA256 || rel == "" || strings.Contains(rel, "..") {
		return "", false
	}
	if info, e := os.Stat(binary); e != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return binary, true
}

// downloadRuntime fetches, verifies and unpacks all archives of entry into stage and checks the binary version. Nothing
// is executed before every archive passed its SHA-256 check.
func (m *ModelManager) downloadRuntime(ctx context.Context, gen string, entry runtimes.Entry, stage string) (string, error) {
	archives := append([]runtimes.Archive{}, entry.Extra...)
	archives = append(archives, entry.Archive) // main archive last: it yields the binary
	var total, done int64
	for _, a := range archives {
		total += a.Size
	}
	files := filepath.Join(stage, "files")
	var binary string
	for i, a := range archives {
		dest := filepath.Join(stage, "archive-"+string(rune('a'+i)))
		offset := done
		err := m.fetchWithRetry(ctx, fetch.Request{
			Client: m.client, URL: a.URL, Size: a.Size, SHA256: a.SHA256, Dest: dest,
			Stall: m.policy.DownloadStall, AllowedHosts: runtimes.DownloadHosts(),
			FreeSpace:  func(string) (uint64, error) { return freeSpace(m.rt.dir) },
			IsDiskFull: isDiskFull,
			Progress: func(d, _ int64) {
				m.update(gen, stateUpdate{State: management.StateRuntimeDownloading, Downloaded: offset + d, Total: total})
			},
		})
		if err != nil {
			return "", err
		}
		done += a.Size
		b, err := runtimes.Extract(dest, files)
		// A companion archive carries libraries only, so "no llama-server" is expected for it.
		if err != nil && (i < len(archives)-1 && err.Error() == "engine_binary_not_found") {
			err = nil
		}
		if err != nil {
			return "", err
		}
		binary = b
		os.Remove(dest)
	}
	if _, err := runtimes.CheckBinary(ctx, binary, RuntimeEnvironment(binary)); err != nil {
		return "", err
	}
	return binary, nil
}

// fetchWithRetry retries stalls and network errors; integrity and disk errors end it immediately.
func (m *ModelManager) fetchWithRetry(ctx context.Context, r fetch.Request) error {
	var err error
	for attempt := 1; attempt <= max(m.policy.DownloadRetries, 1); attempt++ {
		if err = fetch.File(ctx, r); err == nil || ctx.Err() != nil ||
			errors.Is(err, fetch.ErrHashMismatch) || errors.Is(err, fetch.ErrDiskFull) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.policy.DownloadBackoff(attempt)):
		}
	}
	return err
}

// pruneRuntimes deletes the oldest runtime directories beyond keptRuntimes, never the active one.
func (m *ModelManager) pruneRuntimes(active string) {
	entries, err := os.ReadDir(m.rt.dir)
	if err != nil {
		return
	}
	type dated struct {
		name string
		mod  time.Time
	}
	var old []dated
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() || e.Name() == active || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		old = append(old, dated{e.Name(), info.ModTime()})
	}
	sort.Slice(old, func(i, j int) bool { return old[i].mod.After(old[j].mod) })
	for i := keptRuntimes - 1; i < len(old); i++ {
		os.RemoveAll(filepath.Join(m.rt.dir, old[i].name))
	}
}
