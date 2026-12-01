package gateway

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"localaiserver/internal/event"
)

// closingAudit records event order and rejects appends after closed is set, like a closed store.
type closingAudit struct {
	mu     sync.Mutex
	events []string
	closed bool
	late   []string
}

func (a *closingAudit) Append(_ context.Context, e event.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		a.late = append(a.late, e.Type)
		return context.Canceled
	}
	a.events = append(a.events, e.Type+"/"+e.Outcome)
	return nil
}

func TestStopWaitsForTerminalAuditAndRecordsStopped(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer up.Close()
	a := &closingAudit{}
	g, err := New(cfg(node("n", up.URL)), a)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	srv := &http.Server{Handler: g.Handler()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	req, _ := http.NewRequest("POST", "http://"+ln.Addr().String()+"/v1/chat/completions", strings.NewReader(chat))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("X-User-ID", "user-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err = resp.Body.Read(make([]byte, 1)); err != nil { // stream is live
		t.Fatal(err)
	}
	forced, err := g.Stop(srv, 20*time.Millisecond, 5*time.Second)
	if !forced {
		t.Fatalf("expected forced stop, err=%v", err)
	}
	a.mu.Lock()
	a.closed = true // the store is closed only after Stop returned
	got, late := append([]string(nil), a.events...), a.late
	a.mu.Unlock()
	if len(late) != 0 {
		t.Fatalf("audit events lost after close: %v", late)
	}
	terminal := false
	for _, e := range got[:max(len(got)-1, 0)] {
		if strings.HasPrefix(e, "inference.completed") || strings.HasPrefix(e, "inference.failed") {
			terminal = true
		}
	}
	if !terminal || got[len(got)-1] != "gateway.stopped/forced" {
		t.Fatalf("want terminal event then gateway.stopped/forced: %v", got)
	}
}

func TestWaitHonoursContext(t *testing.T) {
	g, err := New(cfg(node("n", "http://127.0.0.1:1")), &closingAudit{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err = g.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	g.inflight.enter()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err = g.Wait(ctx); err == nil {
		t.Fatal("expected timeout")
	}
	g.inflight.leave()
}
