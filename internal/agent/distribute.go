package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"localaiserver/internal/management"
	"localaiserver/internal/tunnel"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// affinityHeader carries the gateway's consistent-routing hash; it is consumed here and never forwarded.
const affinityHeader = management.AffinityHeader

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

// authorize adds the engine API key (if the instance is one we started) to a request for target.
func (r *Runner) authorize(req *http.Request, target *url.URL) {
	r.keys.authorize(req, target.Host)
	if r.Manager != nil {
		r.Manager.keys.authorize(req, target.Host)
	}
}

func (r *Runner) instState(u *url.URL) *instState {
	st, _ := r.insts.LoadOrStore(u.Host, &instState{})
	return st.(*instState)
}

// slotsFor returns the slot count of instance i (0 = unknown).
func (r *Runner) slotsFor(i int) int {
	var slots []int
	if r.slotsFn != nil {
		slots = r.slotsFn()
	} else if r.Manager != nil {
		slots = r.Manager.InstanceSlots()
	}
	if i < len(slots) {
		return slots[i]
	}
	return 0
}

// pick chooses an instance. With an affinity key the rendezvous-hashed instance is used as long as it has a
// free slot (active < slots, or slots unknown); when it is saturated, or there is no key, the ready instance
// with the lowest relative load (active/slots) wins. Instances that failed their last health check are skipped
// (all are used if none is usable, so the request fails visibly instead of hanging).
func (r *Runner) pick(key string) *url.URL {
	all := r.upstreams()
	usable := make([]int, 0, len(all))
	for i, u := range all {
		if st := r.instState(u); !st.checked.Load() || st.ready.Load() {
			usable = append(usable, i)
		}
	}
	if len(usable) == 0 {
		for i := range all {
			usable = append(usable, i)
		}
	}
	if key != "" {
		var bestScore []byte
		hashed := -1
		for _, i := range usable {
			sum := sha256.Sum256([]byte(key + "\x00" + all[i].Host))
			if hashed < 0 || bytes.Compare(sum[:], bestScore) > 0 {
				hashed, bestScore = i, sum[:]
			}
		}
		if slots := r.slotsFor(hashed); slots <= 0 || r.instState(all[hashed]).active.Load() < int64(slots) {
			return all[hashed]
		}
	}
	best, bestLoad := usable[0], 0.0
	for n, i := range usable {
		slots := max(r.slotsFor(i), 1)
		if load := float64(r.instState(all[i]).active.Load()) / float64(slots); n == 0 || load < bestLoad {
			best, bestLoad = i, load
		}
	}
	return all[best]
}

// Handler returns the inference endpoint (chat completions and messages) that reverse-proxies to a picked instance.
func (r *Runner) Handler() http.Handler {
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		target, _ := pr.In.Context().Value(targetKey{}).(*url.URL)
		if target == nil {
			target = r.upstream
		}
		pr.SetURL(target)
		pr.Out.Host = target.Host
		pr.Out.Header.Del("Authorization")
		r.authorize(pr.Out, target) // after stripping the client's credentials: only the engine key goes upstream
		pr.Out.Header.Del("X-User-ID")
		pr.Out.Header.Del(affinityHeader)
		pr.Out.Header.Del(management.KeepAliveHeader)
		pr.Out.Header.Del(management.LoadDeadlineHeader)
		pr.Out.Header.Del("Forwarded")
		pr.Out.Header.Del("X-Forwarded-For")
		pr.Out.Header.Del("X-Forwarded-Host")
		pr.Out.Header.Del("X-Forwarded-Proto")
	}, Transport: r.transport, FlushInterval: -1, ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
		http.Error(w, "local engine unavailable", http.StatusBadGateway)
	}}
	mux := http.NewServeMux()
	serve := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !tunnel.ValidAffinity(req.Header.Get(affinityHeader)) {
			http.Error(w, "invalid affinity", 400)
			return
		}
		req.Body = http.MaxBytesReader(w, req.Body, 16<<20)
		keepAlive := time.Duration(keepAliveSeconds(req.Header)) * time.Second
		release, err := r.ensureLoaded(req.Context(), keepAlive, deadlineSeconds(req.Header))
		if err != nil {
			refuseLoad(w, err)
			return
		}
		defer release()
		target := r.pick(req.Header.Get(affinityHeader))
		st := r.instState(target)
		st.active.Add(1)
		defer st.active.Add(-1)
		proxy.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), targetKey{}, target)))
	})
	mux.Handle("POST /v1/chat/completions", serve)
	mux.Handle("POST /v1/messages", serve)
	mux.Handle("POST /v1/completions", serve)
	mux.Handle("POST /v1/embeddings", serve)
	mux.HandleFunc("POST "+management.LoadPath, func(w http.ResponseWriter, req *http.Request) {
		keepAlive := time.Duration(keepAliveSeconds(req.Header)) * time.Second
		answer, err := r.loadOnly(req.Context(), keepAlive, deadlineSeconds(req.Header))
		if err != nil {
			refuseLoad(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(answer)
	})
	return mux
}

// forwardTask runs a tunnel task through the same instance selection as the inbound handler. The returned
// body keeps the instance's load counter held until it is closed. No client headers are forwarded.
func (r *Runner) forwardTask(ctx context.Context, task tunnel.Task) (*http.Response, error) {
	if !task.Valid() {
		return nil, errors.New("task path or affinity not allowed")
	}
	if task.Path == management.LoadPath {
		wait := time.Duration(task.LoadDeadline) * time.Second
		answer, err := r.loadOnly(ctx, time.Duration(task.KeepAlive)*time.Second, wait)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(bytes.NewReader(answer))}, nil
	}
	release, err := r.ensureLoaded(ctx, time.Duration(task.KeepAlive)*time.Second, time.Duration(task.LoadDeadline)*time.Second)
	if err != nil {
		return nil, err
	}
	target := r.pick(task.Affinity)
	st := r.instState(target)
	st.active.Add(1)
	req, err := http.NewRequestWithContext(ctx, "POST", target.String()+task.Path, bytes.NewReader(task.Body))
	if err != nil {
		st.active.Add(-1)
		release()
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	r.authorize(req, target)
	local := &http.Client{Transport: r.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := local.Do(req)
	if err != nil {
		st.active.Add(-1)
		release()
		return nil, err
	}
	resp.Body = &countedBody{ReadCloser: resp.Body, done: func() { st.active.Add(-1); release() }}
	return resp, nil
}

// loadOnly loads the on-demand engine without running a request, or unloads it for a negative keepAlive. The answer
// body tells an unload's result so the gateway can audit it: {} for a load or without on-demand loading (older
// agents always answer {}).
func (r *Runner) loadOnly(ctx context.Context, keepAlive, gatewayWait time.Duration) ([]byte, error) {
	if keepAlive < 0 {
		if r.Manager == nil {
			return []byte("{}"), nil
		}
		kept := r.Manager.keepActive() // read first: after the unload the keep-alive is no longer the reason
		switch {
		case r.Manager.unload(ctx):
			return []byte(`{"unloaded":true}`), nil
		case kept:
			return []byte(`{"unloaded":false,"reason":"keep_alive"}`), nil
		}
		return []byte(`{"unloaded":false}`), nil
	}
	release, err := r.ensureLoaded(ctx, keepAlive, gatewayWait)
	if err == nil {
		release()
	}
	return []byte("{}"), err
}

// ensureLoaded starts the engine of an on-demand model for a request; the release func ends the request's claim on it.
func (r *Runner) ensureLoaded(ctx context.Context, keepAlive, gatewayWait time.Duration) (func(), error) {
	if r.Manager == nil {
		return func() {}, nil
	}
	return r.Manager.EnsureLoaded(ctx, keepAlive, gatewayWait)
}

// deadlineSeconds reads the gateway's load-deadline header; absent or invalid means unknown (0).
func deadlineSeconds(h http.Header) time.Duration {
	n, err := strconv.Atoi(h.Get(management.LoadDeadlineHeader))
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}

// keepAliveSeconds reads the gateway's keep-alive header; anything but a positive number or KeepAliveUnload is none.
func keepAliveSeconds(h http.Header) int {
	n, err := strconv.Atoi(h.Get(management.KeepAliveHeader))
	if n == management.KeepAliveUnload {
		return n
	}
	if err != nil || n <= 0 {
		return 0
	}
	return min(n, management.MaxKeepAliveSeconds)
}

// loadErrorCode returns the error code of a refused load, or "" for any other error.
func loadErrorCode(err error) string {
	var le *loadError
	if errors.As(err, &le) {
		return le.Code
	}
	return ""
}

// refuseLoad answers a request whose on-demand engine is not up in time; the gateway does not blame the node for it.
func refuseLoad(w http.ResponseWriter, err error) {
	code := loadErrorCode(err)
	if code == "" { // the request itself ended
		http.Error(w, "request cancelled", 499)
		return
	}
	w.Header().Set("Retry-After", "10")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"error":"` + code + `"}`))
}

type countedBody struct {
	io.ReadCloser
	once sync.Once
	done func()
}

func (c *countedBody) Close() error {
	err := c.ReadCloser.Close()
	c.once.Do(c.done)
	return err
}

// Ready is true when at least one engine instance is healthy and serves the configured model alias;
// process liveness alone is insufficient. Each instance's result steers request distribution.
func (r *Runner) Ready(ctx context.Context) bool {
	if r.Manager != nil && r.Manager.Loadable() {
		return true // on demand: the engine starts with the first request
	}
	anyReady := false
	for _, u := range r.upstreams() {
		ok := r.instanceReady(ctx, u)
		st := r.instState(u)
		st.ready.Store(ok)
		if ok {
			r.scanners.markReady(u.Host)
			if r.Manager != nil {
				r.Manager.scanners.markReady(u.Host)
			}
		}
		st.checked.Store(true)
		anyReady = anyReady || ok
	}
	return anyReady
}

func (r *Runner) instanceReady(ctx context.Context, base *url.URL) bool {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &http.Client{Transport: r.transport, Timeout: 3 * time.Second, CheckRedirect: noRedirect}
	req, _ := http.NewRequestWithContext(ctx, "GET", base.String()+"/health", nil)
	r.authorize(req, base)
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	req, _ = http.NewRequestWithContext(ctx, "GET", base.String()+"/v1/models", nil)
	r.authorize(req, base)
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
