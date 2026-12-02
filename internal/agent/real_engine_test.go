package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/management"
	"localaiserver/internal/runtimes"
)

// TestRealEngine launches a real llama-server through the managed supervision path. It is skipped unless
// KIB_REAL_ENGINE (llama-server binary) and KIB_REAL_MODEL (a small GGUF) are set.
func TestRealEngine(t *testing.T) {
	bin, model := os.Getenv("KIB_REAL_ENGINE"), os.Getenv("KIB_REAL_MODEL")
	if bin == "" || model == "" {
		t.Skip("KIB_REAL_ENGINE / KIB_REAL_MODEL not set")
	}
	data, err := os.ReadFile(model)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if ok, err := runtimes.CheckBinary(context.Background(), bin, RuntimeEnvironment(bin)); err != nil || !ok {
		t.Fatalf("version check: known=%v err=%v", ok, err)
	}
	meta := loadModelMeta(model)
	if meta == nil {
		t.Fatal("no model metadata")
	}
	hw := Hardware{RAMBytes: detectRAM(), PhysicalCores: engine.PhysicalCores(), Backend: engine.BackendCPU}
	prof := engine.Auto(hw.Info(), int64(len(data)), engine.Overrides{Model: meta})
	t.Logf("meta=%+v profile=%+v", meta, prof)
	if meta.QuantizableKV != (prof.KVCacheType == "q8_0") {
		t.Fatalf("kv type %s does not follow the head dimension", prof.KVCacheType)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	dir := t.TempDir()
	m := NewModelManager(dir, bin, base, catalog.DefaultAlias, 0, withDetect(func() Hardware { return hw }))
	defer m.Close()
	m.ExistingModel = model
	m.modelCheck = func(string) error { return nil }
	m.report.Generation = "real"
	spec := management.Model{ID: catalog.DefaultAlias, Repository: catalog.Default().Repository, Filename: catalog.Default().Filename,
		Commit: strings.Repeat("a", 40), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		m.execute(ctx, management.Plan{Generation: "real", Action: "start", Model: spec, GPU: "cpu"})
		close(done)
	}()

	client := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(90 * time.Second)
	for {
		if r := m.Report(); r.State == management.StateError {
			t.Fatalf("engine failed: %+v", r)
		}
		if resp, err := client.Get(base + "/health"); err == nil {
			ok := resp.StatusCode == 200
			resp.Body.Close()
			if ok {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("engine not healthy: %+v", m.Report())
		}
		time.Sleep(200 * time.Millisecond)
	}
	key := m.keys.get(hostOf(base))
	if key == "" {
		t.Fatal("no engine api key registered")
	}
	if _, _, _, err := fetchProps(context.Background(), client, base, ""); err == nil {
		t.Fatal("engine accepted a request without the api key")
	}
	slots, per, version, err := fetchProps(context.Background(), client, base, key)
	if err != nil || slots != prof.Slots || per < 1 {
		t.Fatalf("props slots=%d per=%d version=%q err=%v (profile slots %d)", slots, per, version, err, prof.Slots)
	}
	t.Logf("props: slots=%d ctx/slot=%d version=%s", slots, per, version)
	for time.Now().Before(deadline) && m.Report().Slots == 0 {
		time.Sleep(100 * time.Millisecond)
	}
	if r := m.Report(); r.State != management.StateRunning || r.Slots != slots || r.Instances != 1 {
		t.Fatalf("report %+v", r)
	}
	chat, _ := http.NewRequest("POST", base+"/v1/chat/completions",
		strings.NewReader(`{"model":"`+catalog.DefaultAlias+`","messages":[{"role":"user","content":"Once upon a time"}],"max_tokens":8}`))
	chat.Header.Set("Content-Type", "application/json")
	chat.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(chat)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"choices"`) {
		t.Fatalf("chat completion: %d %s", resp.StatusCode, body)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("engine did not stop")
	}
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
		c.Close()
		t.Fatal("engine still listening after stop")
	}
}
