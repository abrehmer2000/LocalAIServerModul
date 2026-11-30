package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

func TestParseNvidiaSMI(t *testing.T) {
	name, v := parseNvidiaSMI("NVIDIA GeForce RTX 4090, 24564\nNVIDIA GeForce RTX 4090, 24564\n")
	if name != "2x NVIDIA GeForce RTX 4090" || v != 2*24564<<20 {
		t.Fatal(name, v)
	}
	name, v = parseNvidiaSMI("RTX A6000, 49140\n")
	if name != "RTX A6000" || v != 49140<<20 {
		t.Fatal(name, v)
	}
	long := "A\x1b[31m" + strings.Repeat("x", 100) + ", 1000"
	if name, _ = parseNvidiaSMI(long); len(name) != 64 || strings.ContainsRune(name, 0x1b) {
		t.Fatalf("not sanitized %q", name)
	}
	if name, v = parseNvidiaSMI("NVIDIA-SMI has failed\n"); name != "" || v != 0 {
		t.Fatal("garbage accepted")
	}
}

func TestParseRocmSMI(t *testing.T) {
	name, v := parseRocmSMI(`{"card0":{"VRAM Total Memory (B)":"17163091968","VRAM Total Used Memory (B)":"1"},"card1":{"VRAM Total Memory (B)":"17163091968"},"system":{"Driver version":"6"}}`)
	if name != "2x AMD GPU" || v != 2*17163091968 {
		t.Fatal(name, v)
	}
	if _, v = parseRocmSMI("not json"); v != 0 {
		t.Fatal("garbage accepted")
	}
}

func TestParseMeminfo(t *testing.T) {
	if got := parseMeminfo("MemTotal:       65843228 kB\nMemFree: 1 kB\n"); got != 65843228<<10 {
		t.Fatal(got)
	}
	if parseMeminfo("nothing") != 0 {
		t.Fatal("expected 0")
	}
}

func TestRedetectRestartsOnceOnChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake engine")
	}
	dir := t.TempDir()
	body := []byte("fixture model")
	sum := sha256.Sum256(body)
	model := filepath.Join(dir, "m.gguf")
	os.WriteFile(model, body, 0600)
	counter := filepath.Join(dir, "starts")
	bin := filepath.Join(dir, "fake-engine")
	os.WriteFile(bin, []byte("#!/bin/sh\necho x >> "+counter+"\nexec sleep 30\n"), 0700)
	starts := func() int { b, _ := os.ReadFile(counter); return strings.Count(string(b), "x") }
	waitStarts := func(n int) {
		t.Helper()
		for i := 0; i < 200 && starts() < n; i++ {
			time.Sleep(25 * time.Millisecond)
		}
		if starts() != n {
			t.Fatalf("starts=%d want %d", starts(), n)
		}
	}
	cpu := Hardware{RAMBytes: 64 << 30, PhysicalCores: 8, Backend: engine.BackendCPU}
	gpu := Hardware{RAMBytes: 64 << 30, VRAMBytes: 24 << 30, GPU: "RTX 4090", PhysicalCores: 8, Backend: engine.BackendCUDA}
	cur := cpu
	old := detectHardware
	detectHardware = func() Hardware { return cur }
	defer func() { detectHardware = old }()
	m := NewModelManager(dir, bin, "http://127.0.0.1:1", catalog.DefaultAlias, 0)
	defer m.Close()
	m.ExistingModel = model
	m.report.Generation = "g"
	spec := management.Model{ID: catalog.DefaultAlias, Repository: catalog.Default().Repository, Filename: catalog.ModelFile, Commit: strings.Repeat("a", 40), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.execute(ctx, management.Plan{Generation: "g", Action: "start", Model: spec, GPU: "auto"})
		close(done)
	}()
	waitStarts(1)
	m.redetect() // unchanged: no restart
	time.Sleep(200 * time.Millisecond)
	if starts() != 1 {
		t.Fatal("restart without change")
	}
	cur = gpu
	m.redetect()
	waitStarts(2)
	if r := m.Report(); r.GPU != "RTX 4090" || r.VRAMBytes != 24<<30 || r.RAMBytes != 64<<30 {
		t.Fatalf("report not updated %+v", r)
	}
	m.redetect() // same hardware again: still exactly one restart
	time.Sleep(300 * time.Millisecond)
	if starts() != 2 {
		t.Fatalf("restart loop: %d", starts())
	}
	cancel()
	<-done
}
