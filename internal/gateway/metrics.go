package gateway

import (
	"fmt"
	"localaiserver/internal/event"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Minimal in-memory metrics in the Prometheus text exposition format (no dependencies).
// Labels are bounded: model comes from the pool (unknown -> "other"), endpoint and
// outcome from fixed sets. No user IDs, key IDs or request content ever appear here.

var durationBuckets = []float64{0.5, 1, 2, 5, 10, 30, 60, 120, 300, 900}
var queueWaitBuckets = []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120}

const otherLabel = "other"

var knownOutcomes = map[string]bool{
	"completed": true, "upstream_failure": true, "upstream_unavailable": true, "timeout_or_cancelled": true,
	"request_too_large": true, "invalid_request": true, "tunnel_capacity": true, "client_disconnected": true,
	"upstream_context_too_large": true, "upstream_invalid_request": true, "upstream_rejected": true,
	"upstream_idle_timeout": true, "stream_interrupted": true, "admin_required": true, "audit_unavailable": true,
	"context_too_large": true, "cross_site_request": true, "internal_error": true, "invalid_api_key": true,
	"invalid_content_type": true, "invalid_upstream": true, "invalid_user_id": true, "model_busy": true,
	"model_not_found": true, "model_unavailable": true, "not_found": true, "shutting_down": true,
	"client_cancelled": true, "user_mismatch": true, "not_supported": true,
	"too_many_auth_failures": true,
}

type histogram struct {
	bounds []float64
	counts [13]uint64 // per bucket (non-cumulative); last = +Inf
	sum    float64
	n      uint64
}

func (h *histogram) observe(v float64) {
	i := sort.SearchFloat64s(h.bounds, v)
	h.counts[i]++
	h.sum += v
	h.n++
}

type reqKey struct{ model, endpoint, class, outcome string }

func lessReqKey(a, b reqKey) bool {
	if a.model != b.model {
		return a.model < b.model
	}
	if a.endpoint != b.endpoint {
		return a.endpoint < b.endpoint
	}
	if a.class != b.class {
		return a.class < b.class
	}
	return a.outcome < b.outcome
}

type metrics struct {
	mu        sync.Mutex
	requests  map[reqKey]uint64
	duration  map[string]*histogram
	queueWait map[string]*histogram
	tokens    map[[2]string]uint64
	endpoints sync.Map // request id -> endpoint label for in-flight inference requests
}

func (m *metrics) init() {
	m.requests = map[reqKey]uint64{}
	m.duration = map[string]*histogram{}
	m.queueWait = map[string]*histogram{}
	m.tokens = map[[2]string]uint64{}
}

func (g *Gateway) metricModel(model string) string {
	if g.pool.Has(model) {
		return model
	}
	return otherLabel
}

func endpointLabel(path string) string {
	switch path {
	case "/v1/chat/completions":
		return "chat"
	case "/v1/messages":
		return "messages"
	case "/v1/completions":
		return "completions"
	case "/v1/embeddings":
		return "embeddings"
	}
	return ""
}

func hist(m map[string]*histogram, k string, bounds []float64) *histogram {
	h := m[k]
	if h == nil {
		h = &histogram{bounds: bounds}
		m[k] = h
	}
	return h
}

// observeQueueWait records the time from arrival to slot grant (or failure).
func (g *Gateway) observeQueueWait(model string, d time.Duration) {
	model = g.metricModel(model)
	g.met.mu.Lock()
	hist(g.met.queueWait, model, queueWaitBuckets).observe(d.Seconds())
	g.met.mu.Unlock()
}

// recordTerminal is called for every audit event; only terminal ones are counted.
func (g *Gateway) recordTerminal(e event.Event) {
	if e.Type != "request.rejected" && e.Type != "inference.completed" && e.Type != "inference.failed" {
		return
	}
	endpoint := otherLabel
	if v, ok := g.met.endpoints.Load(e.RequestID); ok {
		endpoint = v.(string)
	}
	outcome := e.Outcome
	if !knownOutcomes[outcome] {
		outcome = otherLabel
	}
	class := otherLabel
	if e.Status >= 100 && e.Status < 600 {
		class = fmt.Sprintf("%dxx", e.Status/100)
	}
	model := g.metricModel(e.Model)
	m := &g.met
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[reqKey{model, endpoint, class, outcome}]++
	if e.Type != "request.rejected" {
		hist(m.duration, model, durationBuckets).observe(float64(e.DurationMS) / 1000)
	}
	if e.PromptTokens != nil && *e.PromptTokens > 0 {
		m.tokens[[2]string{model, "prompt"}] += uint64(*e.PromptTokens)
	}
	if e.CompletionTokens != nil && *e.CompletionTokens > 0 {
		m.tokens[[2]string{model, "completion"}] += uint64(*e.CompletionTokens)
	}
}

func esc(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

func writeHist(b *strings.Builder, name string, hs map[string]*histogram) {
	models := make([]string, 0, len(hs))
	for k := range hs {
		models = append(models, k)
	}
	sort.Strings(models)
	for _, mo := range models {
		h := hs[mo]
		var cum uint64
		for i, le := range h.bounds {
			cum += h.counts[i]
			fmt.Fprintf(b, "%s_bucket{model=\"%s\",le=\"%g\"} %d\n", name, esc(mo), le, cum)
		}
		fmt.Fprintf(b, "%s_bucket{model=\"%s\",le=\"+Inf\"} %d\n", name, esc(mo), h.n)
		fmt.Fprintf(b, "%s_sum{model=\"%s\"} %g\n%s_count{model=\"%s\"} %d\n", name, esc(mo), h.sum, name, esc(mo), h.n)
	}
}

// MetricsHandler serves the Prometheus text format. Mount it behind Admin.
func (g *Gateway) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		g.writeRequestMetrics(&b)
		g.writeNodeMetrics(&b)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(b.String()))
	})
}

// writeRequestMetrics renders the counters and histograms; the lock keeps one scrape internally consistent.
func (g *Gateway) writeRequestMetrics(b *strings.Builder) {
	m := &g.met
	m.mu.Lock()
	b.WriteString("# HELP kibasis_requests_total Finished requests.\n# TYPE kibasis_requests_total counter\n")
	keys := make([]reqKey, 0, len(m.requests))
	for k := range m.requests {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return lessReqKey(keys[i], keys[j]) })
	for _, k := range keys {
		fmt.Fprintf(
			b,
			"kibasis_requests_total{model=\"%s\",endpoint=\"%s\",status_class=\"%s\",outcome=\"%s\"} %d\n",
			esc(k.model),
			k.endpoint,
			k.class,
			k.outcome,
			m.requests[k],
		)
	}
	b.WriteString("# HELP kibasis_request_duration_seconds Request duration.\n# TYPE kibasis_request_duration_seconds histogram\n")
	writeHist(b, "kibasis_request_duration_seconds", m.duration)
	b.WriteString("# HELP kibasis_queue_wait_seconds Time from arrival to slot grant.\n# TYPE kibasis_queue_wait_seconds histogram\n")
	writeHist(b, "kibasis_queue_wait_seconds", m.queueWait)
	b.WriteString("# HELP kibasis_tokens_total Tokens processed.\n# TYPE kibasis_tokens_total counter\n")
	tk := make([][2]string, 0, len(m.tokens))
	for k := range m.tokens {
		tk = append(tk, k)
	}
	sort.Slice(tk, func(i, j int) bool { return tk[i][0]+tk[i][1] < tk[j][0]+tk[j][1] })
	for _, k := range tk {
		fmt.Fprintf(b, "kibasis_tokens_total{model=\"%s\",kind=\"%s\"} %d\n", esc(k[0]), k[1], m.tokens[k])
	}
	m.mu.Unlock()
}

// writeNodeMetrics renders the per-node and per-model gauges from a pool snapshot.
func (g *Gateway) writeNodeMetrics(b *strings.Builder) {
	snap := g.pool.Snapshot()
	b.WriteString("# HELP kibasis_node_capacity Slots per node.\n# TYPE kibasis_node_capacity gauge\n")
	for _, s := range snap {
		fmt.Fprintf(b, "kibasis_node_capacity{node=\"%s\",model=\"%s\"} %d\n", esc(s.ID), esc(s.Model), s.Capacity)
	}
	b.WriteString("# HELP kibasis_node_active Active requests per node.\n# TYPE kibasis_node_active gauge\n")
	for _, s := range snap {
		fmt.Fprintf(b, "kibasis_node_active{node=\"%s\",model=\"%s\"} %d\n", esc(s.ID), esc(s.Model), s.Active)
	}
	b.WriteString("# HELP kibasis_node_state Node state (value 1 for the current state).\n# TYPE kibasis_node_state gauge\n")
	for _, s := range snap {
		fmt.Fprintf(b, "kibasis_node_state{node=\"%s\",model=\"%s\",state=\"%s\"} 1\n", esc(s.ID), esc(s.Model), esc(s.State))
	}
	b.WriteString("# HELP kibasis_queue_waiting Requests waiting per model.\n# TYPE kibasis_queue_waiting gauge\n")
	seen := map[string]bool{}
	for _, s := range snap {
		if !seen[s.Model] {
			seen[s.Model] = true
			fmt.Fprintf(b, "kibasis_queue_waiting{model=\"%s\"} %d\n", esc(s.Model), s.Queued)
		}
	}
	b.WriteString("# HELP kibasis_node_tokens_per_second Measured generation speed.\n# TYPE kibasis_node_tokens_per_second gauge\n")
	for _, s := range snap {
		fmt.Fprintf(b, "kibasis_node_tokens_per_second{node=\"%s\",model=\"%s\"} %g\n", esc(s.ID), esc(s.Model), s.TokensPerSecond)
	}
}
