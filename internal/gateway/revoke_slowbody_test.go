package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// A request authenticated before the revocation whose body is still arriving must not be
// served: the key is re-checked when the slot is granted. The key ring is left untouched so
// the request authenticates; only the pool learns of the revocation (the race window).
func TestRevokeDuringSlowBodyIsRejectedAtGrant(t *testing.T) {
	hit := make(chan struct{}, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer up.Close()
	a := &memoryAudit{}
	g, err := New(cfg(node("n", up.URL)), a)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	entered := make(chan struct{})
	var once sync.Once
	h := g.Handler()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		h.ServeHTTP(w, r)
	}))
	defer s.Close()

	pr, pw := io.Pipe()
	req, _ := http.NewRequest("POST", s.URL+"/v1/chat/completions", pr)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("X-User-ID", "u")
	code := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			code <- 0
			return
		}
		resp.Body.Close()
		code <- resp.StatusCode
	}()
	<-entered
	g.pool.DropKey("app-01")
	io.WriteString(pw, `{"model":"chat","messages":[{"role":"user","content":"hi"}]}`)
	pw.Close()
	if c := <-code; c != 401 {
		t.Fatalf("got %d, want 401", c)
	}
	select {
	case <-hit:
		t.Fatal("revoked request reached the upstream")
	default:
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rejected := 0
	for _, e := range a.events {
		if e.Type == "inference.completed" {
			t.Fatal("inference.completed after revocation")
		}
		if e.Type == "request.rejected" && e.Outcome == "key_revoked" && e.Status == 401 {
			rejected++
		}
	}
	if rejected != 1 {
		t.Fatalf("%d key_revoked audit events, want 1", rejected)
	}
}
