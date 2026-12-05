package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const manifestJSON = `{"version":"1.3.0","published":"2026-01-01","notes_url":"https://example.org/notes",
"assets":{"windows-msi":{"url":"https://example.org/a.msi","sha256":"ab"}}}`

func keys(t *testing.T) (pub string, sign func([]byte) string) {
	t.Helper()
	p, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(p), func(b []byte) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b))
	}
}

func TestNewer(t *testing.T) {
	cases := []struct {
		candidate, current string
		want               bool
	}{
		{"1.3.0", "1.2.0", true},
		{"v1.10.0", "1.9.9", true},
		{"1.2.0", "1.2.0", false},
		{"1.1.9", "1.2.0", false},
		{"1.2.0", "1.2.0-rc1", true},
		{"1.2.0-rc1", "1.2.0", false},
		{"1.3.0", "dev", false},
		{"garbage", "1.0.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.candidate, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.candidate, c.current, got, c.want)
		}
	}
}

func TestVerify(t *testing.T) {
	pub, sign := keys(t)
	raw := []byte(manifestJSON)
	if err := Verify(raw, []byte(sign(raw)+"\n"), pub); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if Verify([]byte(manifestJSON+" "), []byte(sign(raw)), pub) == nil {
		t.Error("changed manifest accepted")
	}
	otherPub, _ := keys(t)
	if Verify(raw, []byte(sign(raw)), otherPub) == nil {
		t.Error("signature of another key accepted")
	}
	if Verify(raw, []byte(sign(raw)), "") == nil {
		t.Error("missing public key accepted")
	}
	if Verify(raw, []byte("not base64!"), pub) == nil {
		t.Error("garbage signature accepted")
	}
}

func TestParseRejectsNonHTTPSLinks(t *testing.T) {
	bad := `{"version":"1.3.0","assets":{"x":{"url":"javascript:alert(1)"}}}`
	if _, err := Parse([]byte(bad)); err == nil {
		t.Error("javascript: link accepted")
	}
	if _, err := Parse([]byte(`{"version":"x"}`)); err == nil {
		t.Error("invalid version accepted")
	}
}

func TestCheckThrottleAndSignature(t *testing.T) {
	pub, sign := keys(t)
	var gets atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		if r.URL.Path == "/manifest.json.sig" {
			_, _ = w.Write([]byte(sign([]byte(manifestJSON))))
			return
		}
		_, _ = w.Write([]byte(manifestJSON))
	}))
	defer srv.Close()
	now := time.Now()
	c := NewChecker("1.2.0", pub)
	c.Client, c.Now = srv.Client(), func() time.Time { return now }
	u := srv.URL + "/manifest.json"

	st := c.Check(context.Background(), u, true, false)
	if !st.Available || st.Latest == nil || st.Latest.Version != "1.3.0" || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
	c.Check(context.Background(), u, true, false)
	if gets.Load() != 2 {
		t.Fatalf("second call within 24h hit the network: %d GETs", gets.Load())
	}
	now = now.Add(Interval + time.Minute)
	c.Check(context.Background(), u, true, false)
	if gets.Load() != 4 {
		t.Fatalf("check after 24h did not refresh: %d GETs", gets.Load())
	}
	c.Check(context.Background(), u, true, true)
	if gets.Load() != 6 {
		t.Fatalf("forced check did not refresh: %d GETs", gets.Load())
	}
}

func TestCheckDisabledUnconfiguredAndFailing(t *testing.T) {
	pub, _ := keys(t)
	var gets atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gets.Add(1)
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	u := srv.URL + "/manifest.json"

	c := NewChecker("1.2.0", "")
	c.Client = srv.Client()
	if st := c.Check(context.Background(), u, true, true); st.Configured || gets.Load() != 0 {
		t.Errorf("without a key the check must be off: %+v, %d GETs", st, gets.Load())
	}
	c = NewChecker("1.2.0", pub)
	c.Client = srv.Client()
	if st := c.Check(context.Background(), u, false, true); st.Enabled || gets.Load() != 0 {
		t.Errorf("disabled check touched the network: %+v", st)
	}
	st := c.Check(context.Background(), u, true, false)
	if st.Available || st.Error == "" {
		t.Errorf("a manifest with a bad signature must report an error, not an update: %+v", st)
	}
	srv.Close()
	if st = c.Check(context.Background(), u, true, true); st.Available || st.Error == "" {
		t.Errorf("offline check must fail quietly with a note: %+v", st)
	}
}
