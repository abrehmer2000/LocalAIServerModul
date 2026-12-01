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
