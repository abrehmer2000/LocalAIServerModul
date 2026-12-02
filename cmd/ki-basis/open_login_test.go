package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func relayRequest(r *loginRelay, host, remote, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "http://"+host+path, nil)
	req.RemoteAddr = remote
	rec := httptest.NewRecorder()
	r.handler("127.0.0.1:9", func() {}).ServeHTTP(rec, req)
	return rec
}

func TestLoginRelayIsOneTimeAndExpires(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	relay, err := newLoginRelay("http://127.0.0.1:3000/#access=x", clock)
	if err != nil {
		t.Fatal(err)
	}
	path := loginPathPrefix + relay.token
	if rec := relayRequest(relay, "127.0.0.1:9", "127.0.0.1:5000", path); rec.Code != http.StatusFound ||
		rec.Header().Get("Location") != relay.target {
		t.Fatalf("first use = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := relayRequest(relay, "127.0.0.1:9", "127.0.0.1:5000", path); rec.Code != http.StatusNotFound {
		t.Fatalf("second use = %d, want 404", rec.Code)
	}
	expired, _ := newLoginRelay(relay.target, clock)
	now = now.Add(loginLinkTTL + time.Second)
	if rec := relayRequest(expired, "127.0.0.1:9", "127.0.0.1:5000", loginPathPrefix+expired.token); rec.Code != http.StatusNotFound {
		t.Fatalf("expired use = %d, want 404", rec.Code)
	}
}

func TestLoginRelayRejectsForeignPeersAndWrongToken(t *testing.T) {
	t.Parallel()
	relay, _ := newLoginRelay("http://127.0.0.1:3000/", time.Now)
	path := loginPathPrefix + relay.token
	cases := map[string]struct {
		host, remote, path string
		want               int
	}{
		"remote peer":   {"127.0.0.1:9", "192.0.2.7:5000", path, http.StatusForbidden},
		"rebinding":     {"evil.example:9", "127.0.0.1:5000", path, http.StatusForbidden},
		"wrong token":   {"127.0.0.1:9", "127.0.0.1:5000", loginPathPrefix + "nope", http.StatusNotFound},
		"missing token": {"127.0.0.1:9", "127.0.0.1:5000", "/", http.StatusNotFound},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if rec := relayRequest(relay, c.host, c.remote, c.path); rec.Code != c.want {
				t.Fatalf("status = %d, want %d", rec.Code, c.want)
			}
		})
	}
	if rec := relayRequest(relay, "127.0.0.1:9", "127.0.0.1:5000", path); rec.Code != http.StatusFound {
		t.Fatalf("rejected requests must not consume the link, got %d", rec.Code)
	}
}

func TestLoopbackTargetRejectsOpenRedirect(t *testing.T) {
	t.Parallel()
	for target, want := range map[string]bool{
		"http://127.0.0.1:3000/#access=x": true,
		"https://127.0.0.1:3000/":         false,
		"http://evil.example/":            false,
		"http://127.0.0.1@evil.example/":  false,
		"javascript:alert(1)":             false,
	} {
		if got := loopbackTarget(target); got != want {
			t.Errorf("loopbackTarget(%q) = %v, want %v", target, got, want)
		}
	}
}

func TestServeLoginRelayRedirectsOnce(t *testing.T) {
	t.Parallel()
	opened := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serveLoginRelay("http://127.0.0.1:3000/#k", func(u string) { opened <- u }) }()
	link := <-opened
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "http://127.0.0.1:3000/#k" {
		t.Fatalf("relay answered %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
