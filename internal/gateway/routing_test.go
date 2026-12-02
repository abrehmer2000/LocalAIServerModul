package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSameConversationSameNodeAndContextTooLarge(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	backend := func(id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			mu.Lock()
			hits[id]++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
		}))
	}
	a, b := backend("a"), backend("b")
	defer a.Close()
	defer b.Close()
	audit := &memoryAudit{}
	g, err := New(cfg(node("a", a.URL), node("b", b.URL)), audit)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s := httptest.NewServer(g.Handler())
	defer s.Close()

	turn := func(extra string) {
		body := `{"model":"chat","messages":[{"role":"system","content":"S"},{"role":"user","content":"first"}` + extra + `]}`
		resp, err := request(s.URL, testKey, "user-01", body)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status %d", resp.StatusCode)
		}
	}
	turn("")
	turn(`,{"role":"assistant","content":"ok"},{"role":"user","content":"more"}`)
	turn(`,{"role":"assistant","content":"ok"},{"role":"user","content":"more"},{"role":"assistant","content":"ok"},{"role":"user",` +
		`"content":"again"}`)
	mu.Lock()
	if !(hits["a"] == 3 && hits["b"] == 0) && !(hits["a"] == 0 && hits["b"] == 3) {
		t.Fatalf("conversation split across nodes: %v", hits)
	}
	mu.Unlock()

	// Every node reports a small context: the prompt can never fit -> 400 with audit event.
	g.pool.SetCapacity("a", 0, 10)
	g.pool.SetCapacity("b", 0, 10)
	big := `{"model":"chat","messages":[{"role":"user","content":"` + strings.Repeat("x", 400) + `"}]}`
	resp, err := request(s.URL, testKey, "user-01", big)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(body), "context_too_large") {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
	audit.mu.Lock()
	defer audit.mu.Unlock()
	last := audit.events[len(audit.events)-1]
	if last.Type != "request.rejected" || last.Status != 400 || last.Outcome != "context_too_large" {
		t.Fatalf("audit %+v", last)
	}
}
