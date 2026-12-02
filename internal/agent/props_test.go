package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"localaiserver/internal/management"
)

func TestCollectProps(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/props" {
			http.NotFound(w, r)
			return
		}
		calls++
		w.Write([]byte(`{"default_generation_settings":{"n_ctx":12288},"total_slots":3,"build_info":` +
			`"b7000-abc<script>\n!!veryveryveryverylongversiontoken"}`))
	}))
	defer srv.Close()
	m := &ModelManager{engine: srv.URL, report: management.Report{Generation: "g1", State: management.StateRunning, GPU: "RTX"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.collectProps(ctx, "g1", "auto")
	r := m.Report()
	if r.Slots != 3 || r.CtxPerSlot != 4096 || r.Backend != "cuda" {
		t.Fatalf("bad report %+v", r)
	}
	if len(r.EngineVersion) != 32 || r.EngineVersion[:12] != "b7000-abcscr" {
		t.Fatalf("bad version %q", r.EngineVersion)
	}
	m2 := &ModelManager{engine: srv.URL, report: management.Report{Generation: "g1", State: management.StateRunning, GPU: "RTX"}}
	m2.collectProps(ctx, "g1", "cpu")
	if m2.Report().Backend != "cpu" {
		t.Fatal("cpu plan must report cpu")
	}
	m3 := &ModelManager{engine: srv.URL, report: management.Report{Generation: "g2", State: management.StateRunning}}
	m3.collectProps(ctx, "g1", "auto")
	if m3.Report().Slots != 0 {
		t.Fatal("stale generation must not update")
	}
}

func TestCollectPropsRequiresRunning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"default_generation_settings":{"n_ctx":8192},"total_slots":2}`))
	}))
	defer srv.Close()
	m := &ModelManager{engine: srv.URL, report: management.Report{Generation: "g1", State: management.StateStopped}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.collectProps(ctx, "g1", "auto")
	if r := m.Report(); r.Slots != 0 || r.CtxPerSlot != 0 {
		t.Fatalf("non-running state must not be written: %+v", r)
	}
}

func TestSanitizeVersion(t *testing.T) {
	if got := sanitizeVersion("a b/c\x00d"); got != "abcd" {
		t.Fatal(got)
	}
}
