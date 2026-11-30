package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"localaiserver/installer/internal/progress"
)

type fixedState struct{ snapshot progress.Snapshot }

func (f fixedState) Snapshot() progress.Snapshot { return f.snapshot }

func newTestServer(t *testing.T) *Server {
	t.Helper()
	s, err := Listen(fixedState{progress.Snapshot{Phase: progress.Completed, Steps: []progress.Step{{ID: "core", Title: "KI-Basis bauen", Status: progress.Succeeded}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.listener.Close() })
	return s
}

// request sends a request to the handler as if it came through the listener.
func request(s *Server, method, path, host, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	return w
}

func TestURLPointsToLoopbackWithTokenInFragment(t *testing.T) {
	s := newTestServer(t)
	u, err := url.Parse(s.URL())
	if err != nil {
		t.Fatal(err)
	}
	if u.Hostname() != "127.0.0.1" || u.RawQuery != "" || u.Fragment != "token="+s.token {
		t.Fatalf("unexpected URL %s", s.URL())
	}
	if len(s.token) != 64 {
		t.Fatalf("token has %d hex digits, want 64", len(s.token))
	}
}

func TestStateRequiresTheToken(t *testing.T) {
	s := newTestServer(t)
	host := s.listener.Addr().String()
	for name, token := range map[string]string{"missing": "", "wrong": strings.Repeat("0", 64)} {
		if w := request(s, "GET", "/api/state", host, token); w.Code != http.StatusUnauthorized {
			t.Errorf("%s token: status %d, want 401", name, w.Code)
		}
	}
	w := request(s, "GET", "/api/state", host, s.token)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var got progress.Snapshot
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Phase != progress.Completed || len(got.Steps) != 1 {
		t.Fatalf("unexpected state %+v", got)
	}
}

func TestForeignHostNamesAreRejected(t *testing.T) {
	s := newTestServer(t)
	for _, host := range []string{"localhost", "attacker.example", "127.0.0.1"} {
		if w := request(s, "GET", "/", host, ""); w.Code != http.StatusForbidden {
			t.Errorf("host %q: status %d, want 403", host, w.Code)
		}
	}
}

func TestPageIsServedWithStrictHeaders(t *testing.T) {
	s := newTestServer(t)
	w := request(s, "GET", "/", s.listener.Addr().String(), "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "KI-Basis") {
		t.Fatalf("status %d, body %.80q", w.Code, w.Body.String())
	}
	for header, want := range map[string]string{
		"Content-Security-Policy": contentSecurityPolicy,
		"X-Content-Type-Options":  "nosniff",
		"Cache-Control":           "no-store",
	} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestQuitNeedsPostAndTokenAndCanRepeat(t *testing.T) {
	s := newTestServer(t)
	host := s.listener.Addr().String()
	// A GET falls through to the static files; links or prefetching must never quit.
	if w := request(s, "GET", "/api/quit", host, s.token); w.Code == http.StatusNoContent {
		t.Fatal("GET quit was accepted")
	}
	if w := request(s, "POST", "/api/quit", host, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("quit without token: status %d", w.Code)
	}
	select {
	case <-s.QuitRequested():
		t.Fatal("quit signalled by a GET or an unauthenticated POST")
	default:
	}
	for range 2 { // a double click must not panic on a closed channel
		if w := request(s, "POST", "/api/quit", host, s.token); w.Code != http.StatusNoContent {
			t.Fatalf("quit: status %d", w.Code)
		}
	}
	select {
	case <-s.QuitRequested():
	default:
		t.Fatal("quit was not signalled")
	}
}

func TestServeStopsWhenContextEnds(t *testing.T) {
	s := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()

	resp, err := http.Get("http://" + s.listener.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after cancellation")
	}
}
