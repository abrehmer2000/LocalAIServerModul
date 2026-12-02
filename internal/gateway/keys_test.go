package gateway

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"localaiserver/internal/apikey"
)

func TestIdentityComesFromKeyAndSubUserIsOptional(t *testing.T) {
	cases := []struct {
		name    string
		headers []string
		status  int
		sub     string
	}{
		{"no header", nil, 200, ""},
		{"one valid header", []string{"user-01"}, 200, "user-01"},
		{"two headers", []string{"a", "b"}, 400, ""},
		{"invalid header", []string{"bad user"}, 400, ""},
		{"empty header counts as absent", []string{""}, 200, ""},
		{"empty plus valid header", []string{"", "user-02"}, 200, "user-02"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := &memoryAudit{}
			g, err := New(cfg(node("local", "http://127.0.0.1:6543")), a)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			r := httptest.NewRequest("GET", "/v1/models", nil)
			r.Header.Set("Authorization", "Bearer "+testKey)
			for _, h := range c.headers {
				r.Header.Add("X-User-ID", h)
			}
			w := httptest.NewRecorder()
			g.Handler().ServeHTTP(w, r)
			if w.Code != c.status {
				t.Fatalf("status %d, want %d", w.Code, c.status)
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			last := a.events[len(a.events)-1]
			if last.KeyID != "app-01" || last.UserID != "app-01" || last.SubUser != c.sub {
				t.Fatalf("identity key=%q user=%q sub=%q", last.KeyID, last.UserID, last.SubUser)
			}
		})
	}
}

func TestRingReplaceRevokesImmediatelyAndEnforcesScope(t *testing.T) {
	g, err := New(cfg(node("local", "http://127.0.0.1:6543")), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	plain, hash, _ := apikey.New()
	g.Keys().Replace([]apikey.Record{{ID: "k1", Owner: "team", SHA256: hash, Source: apikey.SourceDB}})
	status := func(path string) int {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+plain)
		w := httptest.NewRecorder()
		g.Handler().ServeHTTP(w, r)
		return w.Code
	}
	if status("/v1/models") != http.StatusOK {
		t.Fatal("db key rejected")
	}
	if status("/admin/metrics") != http.StatusForbidden {
		t.Fatal("app key reached admin scope")
	}
	g.Keys().Replace(nil)
	if status("/v1/models") != http.StatusUnauthorized {
		t.Fatal("revoked key still accepted")
	}
}

func TestRingReplaceUnderConcurrentLookups(t *testing.T) {
	_, hash, _ := apikey.New()
	ring := apikey.NewRing([]apikey.Record{{ID: "k", SHA256: hash}})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 500 {
				ring.Lookup([32]byte{})
			}
		}()
	}
	for range 200 {
		ring.Replace([]apikey.Record{{ID: "k", SHA256: hash}})
		ring.Replace(nil)
	}
	wg.Wait()
}
