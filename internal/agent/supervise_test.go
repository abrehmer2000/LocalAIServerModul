package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

func fastPolicy() policy {
	p := defaultPolicy()
	p.Backoff = func(int) time.Duration { return time.Millisecond }
	p.WaitDelay = 100 * time.Millisecond
	return p
}

// fakeEngine writes a shell script that appends a line to a counter file, runs body and returns both paths.
func scriptEngine(t *testing.T, body string) (bin string, starts func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fake engine")
	}
	dir := t.TempDir()
	counter := filepath.Join(dir, "starts")
	bin = filepath.Join(dir, "fake-engine")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho x >> "+counter+"\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return bin, func() int { b, _ := os.ReadFile(counter); return strings.Count(string(b), "x") }
}

func TestSuperviseStopsAfterDeterministicFailure(t *testing.T) {
	bin, starts := scriptEngine(t, "echo 'error: invalid argument: --fit' >&2\nexit 1")
	s := supervisor{binary: bin, policy: fastPolicy(), log: slog.Default()}
	if code := s.run(context.Background()); code != management.ErrEngineTooOld {
		t.Fatal(code)
	}
	if starts() != 1 {
		t.Fatalf("deterministic failure retried: %d starts", starts())
	}
}

func TestSuperviseRetriesUnknownCrashesWithinBudget(t *testing.T) {
	bin, starts := scriptEngine(t, "exit 3")
	s := supervisor{binary: bin, policy: fastPolicy(), log: slog.Default()}
	if code := s.run(context.Background()); code != management.ErrEngineFailed {
		t.Fatal(code)
	}
	if starts() != 5 {
		t.Fatalf("starts=%d", starts())
	}
	missing := supervisor{binary: filepath.Join(t.TempDir(), "nope"), policy: fastPolicy(), log: slog.Default()}
	if code := missing.run(context.Background()); code != management.ErrEngineMissing {
		t.Fatal(code)
	}
}

func TestSuperviseStableRunResetsCrashCounter(t *testing.T) {
	bin, starts := scriptEngine(t, "sleep 0.15\nexit 1")
	pol := fastPolicy()
	pol.MaxCrashes, pol.StableAfter = 2, 50*time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	s := supervisor{binary: bin, policy: pol, log: slog.Default()}
	if code := s.run(ctx); code != "" {
		t.Fatalf("gave up with %q although every run was stable", code)
	}
	if starts() < 4 {
		t.Fatalf("starts=%d, budget was not reset", starts())
	}
	// Without the stability window the same engine is given up after MaxCrashes runs.
	pol.StableAfter = time.Hour
	bin2, starts2 := scriptEngine(t, "sleep 0.05\nexit 1")
	if code := (supervisor{
		binary: bin2,
		policy: pol,
		log:    slog.Default(),
	}).run(context.Background()); code != management.ErrEngineFailed || starts2() != 2 {
		t.Fatal(code, starts2())
	}
}

// One of two instances fails deterministically: the node keeps running with the other one.
func TestOneDeadInstanceKeepsRemainingRunning(t *testing.T) {
	// Instance ports are base and base+1: the second instance fails deterministically.
	base := freeEngineURL(t)
	basePort, _ := strconv.Atoi(base[strings.LastIndex(base, ":")+1:])
	bin, _ := scriptEngine(t, fmt.Sprintf(`case " $* " in *" --port %d "*) echo "failed to load model" >&2; exit 1;; esac
exec sleep 30`, basePort+1))
	dir := t.TempDir()
	body := []byte("fixture model")
	sum := sha256.Sum256(body)
	model := filepath.Join(dir, "m.gguf")
	os.WriteFile(model, body, 0600)
	gpu := Hardware{RAMBytes: 64 << 30, VRAMBytes: 48 << 30, GPU: "2x GPU", PhysicalCores: 8, Backend: engine.BackendCUDA,
		GPUs: []GPU{{Name: "a", VRAMBytes: 24 << 30}, {Name: "b", VRAMBytes: 24 << 30}}}
	pol := fastPolicy()
	m := NewModelManager(dir, bin, base, catalog.DefaultAlias, 0,
		withDetect(func() Hardware { return gpu }), withPolicy(func(p *policy) { *p = pol }))
	defer m.Close()
	m.ExistingModel = model
	m.modelCheck = func(string) error { return nil }
	m.report.Generation = "g"
	spec := management.Model{
		ID:         catalog.DefaultAlias,
		Repository: catalog.Default().Repository,
		Filename:   catalog.Default().Filename,
		Commit:     strings.Repeat("a", 40),
		SHA256:     hex.EncodeToString(sum[:]),
		Size:       int64(len(body)),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.execute(ctx, management.Plan{Generation: "g", Action: "start", Model: spec, GPU: "auto"})
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if r := m.Report(); r.State == management.StateRunning && r.Instances == 1 {
			time.Sleep(200 * time.Millisecond) // stays at one instance, no error
			if r = m.Report(); r.State == management.StateRunning && r.Instances == 1 {
				cancel()
				<-done
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected running with 1 instance, got %+v", m.Report())
}

func TestAllInstancesFailingReportsDiagnosedCode(t *testing.T) {
	bin, starts := scriptEngine(t, "echo 'llama_model_load: error loading model' >&2\nexit 1")
	dir := t.TempDir()
	body := []byte("fixture model")
	sum := sha256.Sum256(body)
	model := filepath.Join(dir, "m.gguf")
	os.WriteFile(model, body, 0600)
	m := NewModelManager(dir, bin, freeEngineURL(t), catalog.DefaultAlias, 0,
		withDetect(func() Hardware { return Hardware{RAMBytes: 64 << 30, PhysicalCores: 8, Backend: engine.BackendCPU} }),
		withPolicy(func(p *policy) { *p = fastPolicy() }))
	defer m.Close()
	m.ExistingModel = model
	m.modelCheck = func(string) error { return nil }
	m.report.Generation = "g"
	spec := management.Model{
		ID:         catalog.DefaultAlias,
		Repository: catalog.Default().Repository,
		Filename:   catalog.Default().Filename,
		Commit:     strings.Repeat("a", 40),
		SHA256:     hex.EncodeToString(sum[:]),
		Size:       int64(len(body)),
	}
	m.execute(context.Background(), management.Plan{Generation: "g", Action: "start", Model: spec})
	if r := m.Report(); r.State != management.StateError || r.Error != management.ErrModelLoadFailed {
		t.Fatalf("%+v", r)
	}
	if starts() != 1 {
		t.Fatalf("starts=%d", starts())
	}
}

func TestDownloadStallIsAbortedAndRetried(t *testing.T) {
	body := []byte("0123456789abcdef")
	sum := sha256.Sum256(body)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			w.Header().Set("Content-Length", "16")
			w.WriteHeader(200)
			w.Write(body[:4])
			w.(http.Flusher).Flush()
			<-r.Context().Done() // hang until the client gives up
			return
		}
		if rg := r.Header.Get("Range"); rg != "bytes=4-" {
			t.Errorf("retry did not resume: %q", rg)
		}
		w.Header().Set("Content-Range", "bytes 4-15/16")
		w.WriteHeader(206)
		w.Write(body[4:])
	}))
	defer srv.Close()
	spec := management.Model{
		ID:         catalog.DefaultAlias,
		Repository: catalog.Default().Repository,
		Filename:   catalog.Default().Filename,
		Commit:     strings.Repeat("a", 40),
		SHA256:     hex.EncodeToString(sum[:]),
		Size:       int64(len(body)),
	}
	dir := t.TempDir()
	path := filepath.Join(dir, spec.SHA256+".gguf")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r2 := r.Clone(r.Context())
		u := *r.URL
		u.Scheme, u.Host = "http", strings.TrimPrefix(srv.URL, "http://")
		r2.URL = &u
		return http.DefaultTransport.RoundTrip(r2)
	})}
	m := NewModelManager(dir, "", "http://127.0.0.1:1", spec.ID, 1, withClient(client), withPolicy(func(p *policy) {
		p.DownloadStall, p.DownloadRetries = 150*time.Millisecond, 3
		p.DownloadBackoff = func(int) time.Duration { return time.Millisecond }
	}))
	defer m.Close()
	m.report.Generation = "g"
	plan := management.Plan{Generation: "g", Action: "download", Model: spec}
	if err := m.download(context.Background(), plan, path); err != errDownloadStalled || downloadCode(err) != management.ErrDownloadStalled {
		t.Fatalf("first attempt: %v", err)
	}
	if err := m.downloadWithRetry(context.Background(), plan, path); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(body) {
		t.Fatal("download incomplete")
	}
}

// freeEngineURL returns an engine URL on a port that is free right now, so parallel test
// runs do not see each other's engines as "external_engine_running".
func freeEngineURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return "http://" + l.Addr().String()
}
