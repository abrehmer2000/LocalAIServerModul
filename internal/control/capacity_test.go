package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"localaiserver/internal/agent"
	"localaiserver/internal/config"
	"localaiserver/internal/pki"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReportedCapacity(t *testing.T) {
	f := setup(t)
	n := config.Node{ID: "node-01", URL: "https://127.0.0.1:1", Model: "chat", UpstreamModel: "m", Revision: "r1", Capacity: 4}
	token := "jt_" + strings.Repeat("a", 64)
	f.grant(n, token, time.Now().Add(time.Minute))
	statePath := filepath.Join(f.dir, "identity.json")
	if err := agent.Join(context.Background(), f.server.URL, token, f.c.ControlCACert, statePath); err != nil {
		t.Fatal(err)
	}
	st, err := agent.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(st.Identity.Certificate), []byte(st.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(f.c.ControlCACert)
	roots, _ := pki.Roots(data)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair}}}, Timeout: 5 * time.Second}
	post := func(body []byte) int {
		t.Helper()
		resp, err := client.Post(f.server.URL+"/internal/heartbeat", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	beat := func(report map[string]any) int {
		body, _ := json.Marshal(map[string]any{"ready": true, "report": report})
		return post(body)
	}
	capacity := func() int {
		for _, s := range f.g.Pool().Snapshot() {
			if s.ID == "node-01" {
				return s.Capacity
			}
		}
		return -1
	}
	events := func() int {
		recs, err := f.store.Recent(context.Background(), 100)
		if err != nil {
			t.Fatal(err)
		}
		c := 0
		for _, r := range recs {
			if r.Event.Type == "node.capacity_changed" {
				c++
			}
		}
		return c
	}
	if got := capacity(); got != 4 {
		t.Fatalf("initial capacity %d", got)
	}
	if c := beat(map[string]any{"state": "starting", "slots": 8}); c != 200 || capacity() != 4 || events() != 0 {
		t.Fatalf("starting changed capacity: %d %d %d", c, capacity(), events())
	}
	good := map[string]any{"state": "running", "slots": 3, "ctx_per_slot": 4096, "backend": "cuda", "decode_tps": 40.5, "engine_version": "b7000-1.x_y"}
	if c := beat(good); c != 200 || capacity() != 3 || events() != 1 {
		t.Fatalf("running: %d %d %d", c, capacity(), events())
	}
	if c := beat(good); c != 200 || events() != 1 {
		t.Fatalf("repeat: %d %d", c, events())
	}
	for name, mod := range map[string]map[string]any{
		"slots":   {"slots": 65},
		"neg":     {"slots": -1},
		"ctx":     {"ctx_per_slot": 100},
		"backend": {"backend": "tpu"},
		"version": {"engine_version": "1.0;rm"},
		"long":    {"engine_version": strings.Repeat("a", 33)},
		"tps":     {"decode_tps": 2e6},
		"negtps":  {"prompt_tps": -1},
	} {
		r := map[string]any{"state": "running", "slots": 4}
		for k, v := range mod {
			r[k] = v
		}
		if c := beat(r); c != 400 {
			t.Fatalf("%s accepted: %d", name, c)
		}
	}
	if c := post([]byte(`{"ready":true,"report":{"state":"running","slots":4,"decode_tps":NaN}}`)); c != 400 || capacity() != 3 || events() != 1 {
		t.Fatalf("NaN: %d", c)
	}
	if c := beat(map[string]any{"state": "stopped", "slots": 2}); c != 200 || capacity() != 3 || events() != 1 {
		t.Fatalf("stopped changed capacity: %d %d", c, capacity())
	}
	// Reports above the administrator grant are clamped to it.
	if c := beat(map[string]any{"state": "running", "slots": 9}); c != 200 || capacity() != 4 || events() != 2 {
		t.Fatalf("not clamped to grant: %d %d", capacity(), events())
	}
	if c := beat(map[string]any{"state": "running", "slots": 9}); c != 200 || events() != 2 {
		t.Fatalf("repeat clamped report logged again: %d", events())
	}
}
