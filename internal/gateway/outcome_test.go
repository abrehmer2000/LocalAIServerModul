package gateway

import (
	"io"
	"localaiserver/internal/tunnel"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type errTransport struct{ err error }

func (e errTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, e.err }

// Client-side tunnel errors answer 413 / 400 and never count against the node.
func TestTunnelSentinelsAreNeutral(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
	}{{tunnel.ErrRequestTooLarge, 413}, {tunnel.ErrInvalidRequest, 400}} {
		url, _, g := setupG(t, func(w http.ResponseWriter, r *http.Request) {})
		g.pool.SetTransport("n", errTransport{c.err})
		for i := 0; i < 4; i++ {
			if code, body := post(t, url, "/v1/chat/completions", chatBody); code != c.status {
				t.Fatalf("%v: status %d: %s", c.err, code, body)
			}
		}
		if st := g.pool.Snapshot()[0]; st.ConsecutiveFailures != 0 || st.State != "configured" {
			t.Fatalf("%v counted against node: %+v", c.err, st)
		}
	}
}

// An on-demand node that is still loading its model answers 503 model_loading: the client is told to retry
// and the node is not counted as failed, however often it happens.
func TestModelLoadingIsNeutralForTheNode(t *testing.T) {
	url, _, g := setupG(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		io.WriteString(w, `{"error":"model_loading"}`)
	})
	for i := 0; i < 5; i++ {
		req, _ := http.NewRequest("POST", url+"/v1/chat/completions", strings.NewReader(chatBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("X-User-ID", "user-01")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "10" || !strings.Contains(string(b), "model_loading") {
			t.Fatalf("status %d retry-after %q: %s", resp.StatusCode, resp.Header.Get("Retry-After"), b)
		}
	}
	if st := g.pool.Snapshot()[0]; st.ConsecutiveFailures != 0 || st.State != "configured" {
		t.Fatalf("model_loading counted against node: %+v", st)
	}
}

// The rebuilt upstream body must not HTML-escape <, > and &.
func TestUpstreamBodyNotHTMLEscaped(t *testing.T) {
	var got atomic.Value
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.Store(string(b))
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[]}`)
	})
	req := `{"model":"chat","messages":[{"role":"user","content":"a<b>&c"}]}`
	if code, body := post(t, url, "/v1/chat/completions", req); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if s, _ := got.Load().(string); !strings.Contains(s, "a<b>&c") || strings.Contains(s, "\\u003c") {
		t.Fatalf("escaped upstream body: %q", s)
	}
	msg := `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":"a<b>&c"}]}`
	got.Store("")
	post(t, url, "/v1/messages", msg)
	if s, _ := got.Load().(string); !strings.Contains(s, "a<b>&c") {
		t.Fatalf("escaped anthropic upstream body: %s", s)
	}
}
