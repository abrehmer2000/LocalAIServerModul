package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/config"
)

const adminTestKey = "admin-test-only-key"

func metricsServer(t *testing.T) (*httptest.Server, *Gateway) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(up.Close)
	c := cfg(node("n", up.URL))
	h := sha256.Sum256([]byte(adminTestKey))
	c.Keys = append(c.Keys, config.Key{ID: "adm-01", SHA256: hex.EncodeToString(h[:]), Admin: true})
	g, err := New(c, &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	return s, g
}

func scrape(t *testing.T, url, key string) (int, string, http.Header) {
	req, _ := http.NewRequest("GET", url+"/admin/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-User-ID", "ops")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestMetricsRequireAdmin(t *testing.T) {
	s, _ := metricsServer(t)
	if code, _, _ := scrape(t, s.URL, testKey); code != 403 {
		t.Fatalf("non-admin key: %d", code)
	}
	if code, _, _ := scrape(t, s.URL, "wrong"); code != 401 && code != 403 {
		t.Fatalf("bad key: %d", code)
	}
	code, _, h := scrape(t, s.URL, adminTestKey)
	if code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("admin: %d %q", code, h.Get("Content-Type"))
	}
}

func TestMetricsCountCompletedAndRejected(t *testing.T) {
	s, _ := metricsServer(t)
	resp, err := request(s.URL, testKey, "user-01", chat)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	resp, _ = request(s.URL, testKey, "user-01", strings.Replace(chat, `"chat"`, `"surprise-model"`, 1))
	resp.Body.Close()
	_, body, _ := scrape(t, s.URL, adminTestKey)
	for _, want := range []string{
		`kibasis_requests_total{model="chat",endpoint="chat",status_class="2xx",outcome="completed"} 1`,
		`status_class="4xx",outcome="model_not_found"} 1`,
		`kibasis_queue_wait_seconds_count{model="chat"} 1`,
		`kibasis_request_duration_seconds_count{model="chat"} 1`,
		`kibasis_node_capacity{node="n",model="chat"} 1`,
		`kibasis_node_state{node="n",model="chat",state="configured"} 1`,
		`kibasis_queue_waiting{model="chat"} 0`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	if strings.Contains(
		body,
		"surprise-model",
	) || strings.Contains(body, "user-01") || strings.Contains(body, "app-01") || strings.Contains(body, "PROMPT_SECRET") {
		t.Errorf("unbounded or sensitive label leaked:\n%s", body)
	}
	if n := strings.Count(body, "kibasis_queue_waiting{"); n != 1 {
		t.Errorf("queue_waiting emitted %d times", n)
	}
}

func TestMetricsExpositionFormat(t *testing.T) {
	s, _ := metricsServer(t)
	resp, _ := request(s.URL, testKey, "user-01", chat)
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	_, body, _ := scrape(t, s.URL, adminTestKey)
	line := regexp.MustCompile(`^[a-z_]+(\{([a-z_]+="[^"]*",?)+\})? [0-9.e+-]+$`)
	for _, l := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.HasPrefix(l, "# HELP ") || strings.HasPrefix(l, "# TYPE ") {
			continue
		}
		if !line.MatchString(l) {
			t.Errorf("bad line %q", l)
		}
	}
}

func TestMetricsLabelCardinalityBounded(t *testing.T) {
	_, g := metricsServer(t)
	if got := g.metricModel("made-up"); got != "other" {
		t.Fatal(got)
	}
	g.observeQueueWait("made-up", time.Second)
	g.met.mu.Lock()
	defer g.met.mu.Unlock()
	if len(g.met.queueWait) != 1 || g.met.queueWait["other"] == nil {
		t.Fatalf("%v", g.met.queueWait)
	}
}
