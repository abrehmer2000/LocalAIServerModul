package gateway

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"localaiserver/internal/pool"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, body string) rtFunc {
	return func(*http.Request) (*http.Response, error) {
		h := http.Header{"Content-Type": {"application/json"}}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

// agentGateway builds a gateway whose model "chat" is served by outbound agent nodes with the given transports.
func agentGateway(t *testing.T, agents map[string]http.RoundTripper, order []string) (string, *Gateway) {
	t.Helper()
	filler := node("filler", "http://127.0.0.1:1") // the config needs a node; it serves another model
	filler.Model = "other"
	g, err := New(cfg(filler), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	for _, id := range order {
		n := node(id, "https://"+id+".invalid")
		n.Connection = "outbound"
		if err = g.pool.AddDynamic(n, &tls.Config{MinVersion: tls.VersionTLS12}, func() pool.Auth { return pool.AuthYes }); err != nil {
			t.Fatal(err)
		}
		g.pool.Heartbeat(id, true, time.Minute)
		g.pool.SetEngine(id, pool.Engine{Running: true})
		g.pool.SetTransport(id, agents[id])
	}
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	return s.URL, g
}

// An agent still loading its model (503 model_loading / insufficient_memory_slot) is skipped once in favour of
// another node; the first node is not counted as failed.
func TestLoadingAgentReroutesOnce(t *testing.T) {
	for _, code := range []string{"model_loading", "insufficient_memory_slot"} {
		var hits atomic.Int32
		ok := rtFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			return reply(200, `{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)(r)
		})
		url, g := agentGateway(t, map[string]http.RoundTripper{
			"a1": reply(503, `{"error":"`+code+`"}`), "a2": ok,
		}, []string{"a1", "a2"})
		if status, body := post(t, url, "/v1/chat/completions", chatBody); status != 200 {
			t.Fatalf("%s: status %d: %s", code, status, body)
		}
		if hits.Load() != 1 {
			t.Fatalf("%s: second node hit %d times", code, hits.Load())
		}
		for _, st := range g.pool.Snapshot() {
			if st.ConsecutiveFailures != 0 {
				t.Fatalf("%s: node counted as failed: %+v", code, st)
			}
		}
	}
}

// With no other node (or when the other one is loading too) the client gets the 503 with Retry-After.
func TestLoadingAgentWithoutAlternativeStays503(t *testing.T) {
	var hits atomic.Int32
	loading := rtFunc(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		return reply(503, `{"error":"model_loading"}`)(r)
	})
	for _, order := range [][]string{{"a1"}, {"a1", "a2"}} {
		hits.Store(0)
		url, _ := agentGateway(t, map[string]http.RoundTripper{"a1": loading, "a2": loading}, order)
		req, _ := http.NewRequest("POST", url+"/v1/chat/completions", strings.NewReader(chatBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "10" || !strings.Contains(string(b), "model_loading") {
			t.Fatalf("%v: status %d retry-after %q: %s", order, resp.StatusCode, resp.Header.Get("Retry-After"), b)
		}
		if int(hits.Load()) != len(order) { // at most one retry, never a loop
			t.Fatalf("%v: %d upstream calls", order, hits.Load())
		}
	}
}
