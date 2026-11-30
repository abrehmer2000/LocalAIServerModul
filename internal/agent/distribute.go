package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"time"
)

// affinityHeader carries the gateway's consistent-routing hash; it is consumed here and never forwarded.
const affinityHeader = "X-KI-Affinity"

// instState tracks one engine instance: in-flight requests and last health result.
type instState struct {
	active  atomic.Int64
	checked atomic.Bool
	ready   atomic.Bool
}

type targetKey struct{}

// upstreams returns the local instance URLs (the configured engine URL when no manager runs several).
func (r *Runner) upstreams() []*url.URL {
	if r.instances != nil {
		return r.instances()
	}
	if r.Manager != nil {
		return r.Manager.InstanceURLs()
	}
	return []*url.URL{r.upstream}
}

func (r *Runner) instState(u *url.URL) *instState {
	st, _ := r.insts.LoadOrStore(u.Host, &instState{})
	return st.(*instState)
}

// pick chooses an instance: rendezvous hashing over usable instances when an affinity key exists,
// otherwise the one with the fewest active requests. Instances that failed their last health check are skipped
// (all are used if none is usable, so the request fails visibly instead of hanging).
func (r *Runner) pick(key string) *url.URL {
	all := r.upstreams()
	usable := make([]*url.URL, 0, len(all))
	for _, u := range all {
		if st := r.instState(u); !st.checked.Load() || st.ready.Load() {
			usable = append(usable, u)
		}
	}
	if len(usable) == 0 {
		usable = all
	}
	best, bestScore, bestActive := usable[0], []byte(nil), int64(0)
	for i, u := range usable {
		if key != "" {
			sum := sha256.Sum256([]byte(key + "\x00" + u.Host))
			if i == 0 || bytes.Compare(sum[:], bestScore) > 0 {
				best, bestScore = u, sum[:]
			}
			continue
		}
		if a := r.instState(u).active.Load(); i == 0 || a < bestActive {
			best, bestActive = u, a
		}
	}
	return best
}

func (r *Runner) Handler() http.Handler {
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		target, _ := pr.In.Context().Value(targetKey{}).(*url.URL)
		if target == nil {
			target = r.upstream
		}
		pr.SetURL(target)
		pr.Out.Host = target.Host
		pr.Out.Header.Del("Authorization")
		pr.Out.Header.Del("X-User-ID")
		pr.Out.Header.Del(affinityHeader)
		pr.Out.Header.Del("Forwarded")
		pr.Out.Header.Del("X-Forwarded-For")
		pr.Out.Header.Del("X-Forwarded-Host")
		pr.Out.Header.Del("X-Forwarded-Proto")
	}, Transport: r.transport, FlushInterval: -1, ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
		http.Error(w, "local engine unavailable", 502)
	}}
	mux := http.NewServeMux()
	mux.Handle("POST /v1/chat/completions", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.Body = http.MaxBytesReader(w, req.Body, 16<<20)
		target := r.pick(req.Header.Get(affinityHeader))
		st := r.instState(target)
		st.active.Add(1)
		defer st.active.Add(-1)
		proxy.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), targetKey{}, target)))
	}))
	return mux
}

// Ready is true when at least one engine instance is healthy and serves the configured model alias;
// process liveness alone is insufficient. Each instance's result steers request distribution.
func (r *Runner) Ready(ctx context.Context) bool {
	anyReady := false
	for _, u := range r.upstreams() {
		ok := r.instanceReady(ctx, u)
		st := r.instState(u)
		st.ready.Store(ok)
		st.checked.Store(true)
		anyReady = anyReady || ok
	}
	return anyReady
}

func (r *Runner) instanceReady(ctx context.Context, base *url.URL) bool {
	c := &http.Client{Transport: r.transport, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(ctx, "GET", base.String()+"/health", nil)
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	req, _ = http.NewRequestWithContext(ctx, "GET", base.String()+"/v1/models", nil)
	resp, err = c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&models) != nil {
		return false
	}
	r.mu.RLock()
	expected := r.state.Identity.Node.UpstreamModel
	r.mu.RUnlock()
	for _, m := range models.Data {
		if m.ID == expected {
			return true
		}
	}
	return false
}
