package agent

import (
	"context"
	"io"
	"localaiserver/internal/management"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"localaiserver/internal/tunnel"
)

type pathEngine struct {
	srv   *httptest.Server
	mu    sync.Mutex
	paths []string
	auth  string
}

func newPathEngine(t *testing.T) *pathEngine {
	f := &pathEngine{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
		case "/v1/models":
			w.Write([]byte(`{"data":[{"id":"m"}]}`))
		default:
			f.mu.Lock()
			f.paths = append(f.paths, r.URL.Path)
			f.auth = r.Header.Get("Authorization") + r.Header.Get(affinityHeader)
			f.mu.Unlock()
			io.WriteString(w, `{"ok":true}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *pathEngine) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

func pathRunner(fs ...*pathEngine) *Runner {
	var urls []*url.URL
	for _, f := range fs {
		u, _ := url.Parse(f.srv.URL)
		urls = append(urls, u)
	}
	return distRunner2(urls)
}

func TestOutboundTaskReachesMessagesEndpoint(t *testing.T) {
	a := newPathEngine(t)
	r := pathRunner(a)
	resp, err := r.forwardTask(context.Background(), tunnel.Task{ID: strings.Repeat("a", 32), Path: "/v1/messages", Body: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if p := a.seen(); len(p) != 1 || p[0] != "/v1/messages" {
		t.Fatal(p)
	}
	if _, err := r.forwardTask(context.Background(), tunnel.Task{Path: "/v1/embeddings"}); err == nil {
		t.Fatal("disallowed path accepted")
	}
	if _, err := r.forwardTask(context.Background(), tunnel.Task{Path: "/v1/messages", Affinity: "zz"}); err == nil {
		t.Fatal("bad affinity accepted")
	}
	if r.instState(r.upstreams()[0]).active.Load() != 0 {
		t.Fatal("load counter leaked")
	}
}

func TestTunnelAffinityConsistentAcrossInstances(t *testing.T) {
	a, b, c := newPathEngine(t), newPathEngine(t), newPathEngine(t)
	r := pathRunner(a, b, c)
	br := tunnel.New()
	defer br.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: br.Transport("n")}
	go func() {
		for ctx.Err() == nil {
			task, err := br.Poll(ctx, "n")
			if err != nil {
				return
			}
			go func() {
				resp, err := r.forwardTask(ctx, task)
				if err != nil {
					return
				}
				defer resp.Body.Close()
				br.Deliver(ctx, "n", task.ID, resp.StatusCode, "application/json", resp.Body)
			}()
		}
	}()
	for i := 0; i < 5; i++ {
		req, _ := http.NewRequest("POST", "https://agent.invalid/v1/messages", strings.NewReader(`{}`))
		req.Header.Set(management.AffinityHeader, "abcdef0123")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	nonzero := 0
	for _, f := range []*pathEngine{a, b, c} {
		if n := len(f.seen()); n > 0 {
			nonzero++
			if n != 5 || f.seen()[0] != "/v1/messages" {
				t.Fatal(f.seen())
			}
		}
	}
	if nonzero != 1 {
		t.Fatal("affinity not consistent through tunnel")
	}
}

func TestInboundMessagesEndpoint(t *testing.T) {
	a := newPathEngine(t)
	h := pathRunner(a).Handler()
	req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set(affinityHeader, "ab12")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || len(a.seen()) != 1 || a.seen()[0] != "/v1/messages" {
		t.Fatal(rec.Code, a.seen())
	}
	if a.auth != "" {
		t.Fatal("headers leaked", a.auth)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader("{}")))
	if rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}
