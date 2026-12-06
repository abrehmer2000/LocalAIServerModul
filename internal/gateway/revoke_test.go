package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestRevokeFailsQueuedWaitersAndLetsRunningFinish(t *testing.T) {
	started, finish := make(chan struct{}, 1), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-finish
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer up.Close()
	a := &memoryAudit{}
	c := cfg(node("n", up.URL))
	c.TimeoutSeconds, c.QueueWaitSeconds = 60, 30
	g, err := New(c, a)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()
	body := `{"model":"chat","messages":[{"role":"user","content":"hi"}]}`
	var wg sync.WaitGroup
	running := make(chan int, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := request(s.URL, testKey, "u", body)
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
		running <- resp.StatusCode
	}()
	<-started
	const waiting = 10
	codes := make(chan int, waiting)
	for range waiting {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := request(s.URL, testKey, "u", body)
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	waitQueued(t, g, waiting)
	t0 := time.Now()
	g.Keys().Replace(nil)
	if n := g.pool.DropKey("app-01"); n != waiting {
		t.Fatalf("dropped %d, want %d", n, waiting)
	}
	for range waiting {
		if code := <-codes; code != 401 {
			t.Fatalf("queued waiter got %d, want 401", code)
		}
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("waiters failed after %v", d)
	}
	close(finish)
	wg.Wait()
	if code := <-running; code != 200 {
		t.Fatalf("running request got %d, want 200", code)
	}
	n := 0
	a.mu.Lock()
	for _, e := range a.events {
		if e.Type == "request.rejected" && e.Outcome == "key_revoked" && e.Status == 401 {
			n++
		}
	}
	a.mu.Unlock()
	if n != waiting {
		t.Fatalf("%d key_revoked audit events, want %d", n, waiting)
	}
}
