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

// fakeSession offers one action, "go", and records what it received.
type fakeSession struct {
	acted []string
	input Input
}

func (f *fakeSession) View() View {
	return View{Title: "Bereit", Steps: []progress.Step{{ID: "core", Title: "KI-Basis bauen", Status: progress.Succeeded}},
		Actions: []Action{{ID: "go", Label: "Los", Primary: true}}}
}

func (f *fakeSession) Act(action string, input Input) error {
	if action != "go" {
		return ErrUnavailable
	}
	f.acted, f.input = append(f.acted, action), input
	return nil
}

func newTestServer(t *testing.T) *Server {
	t.Helper()
	s, err := Listen(&fakeSession{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.listener.Close() })
	return s
}

// request sends a request to the handler as if it came through the listener.
func request(s *Server, method, path, host, token string) *httptest.ResponseRecorder {
	return requestWithBody(s, method, path, host, token, "")
}

func requestWithBody(s *Server, method, path, host, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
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

func TestViewRequiresTheToken(t *testing.T) {
	s := newTestServer(t)
	host := s.listener.Addr().String()
	for name, token := range map[string]string{"missing": "", "wrong": strings.Repeat("0", 64)} {
		if w := request(s, "GET", "/api/view", host, token); w.Code != http.StatusUnauthorized {
			t.Errorf("%s token: status %d, want 401", name, w.Code)
		}
	}
	w := request(s, "GET", "/api/view", host, s.token)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var got View
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Title != "Bereit" || len(got.Steps) != 1 || len(got.Actions) != 1 {
		t.Fatalf("unexpected view %+v", got)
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

func TestActionsAreForwardedWithOptions(t *testing.T) {
	s := newTestServer(t)
	session := s.session.(*fakeSession)
	host := s.listener.Addr().String()
	w := requestWithBody(s, "POST", "/api/action", host, s.token, `{"action":"go","options":{"remove_data":true},"choices":{"role":"agent"}}`)
	if w.Code != http.StatusNoContent || len(session.acted) != 1 || !session.input.Options["remove_data"] || session.input.Choices["role"] != "agent" {
		t.Fatalf("status %d, session %+v", w.Code, session)
	}
}

func TestActionRejections(t *testing.T) {
	s := newTestServer(t)
	session := s.session.(*fakeSession)
	host := s.listener.Addr().String()
	cases := map[string]struct {
		method, token, body string
		want                int
	}{
		"without token":     {"POST", "", `{"action":"go"}`, http.StatusUnauthorized},
		"unknown action":    {"POST", s.token, `{"action":"other"}`, http.StatusConflict},
		"unknown field":     {"POST", s.token, `{"action":"go","extra":1}`, http.StatusBadRequest},
		"empty action":      {"POST", s.token, `{}`, http.StatusBadRequest},
		"GET falls through": {"GET", s.token, "", http.StatusNotFound},
	}
	for name, c := range cases {
		if w := requestWithBody(s, c.method, "/api/action", host, c.token, c.body); w.Code != c.want {
			t.Errorf("%s: status %d, want %d", name, w.Code, c.want)
		}
	}
	if len(session.acted) != 0 {
		t.Fatalf("rejected requests reached the session: %v", session.acted)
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

func TestAuthenticatedRequestsCountAsContact(t *testing.T) {
	s := newTestServer(t)
	s.contact.Store(0)
	request(s, "GET", "/api/view", s.listener.Addr().String(), "")
	if !s.LastContact().Equal(time.Unix(0, 0)) {
		t.Fatal("a request without token counted as contact")
	}
	request(s, "GET", "/api/view", s.listener.Addr().String(), s.token)
	if time.Since(s.LastContact()) > time.Minute {
		t.Fatalf("last contact %v", s.LastContact())
	}
}
