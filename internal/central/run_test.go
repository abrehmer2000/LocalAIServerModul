package central

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"localaiserver/internal/store"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// waitFor polls cond until the deadline; the listeners start asynchronously.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startRun(t *testing.T, o Options) (cancel func(), done chan error) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done = make(chan error, 1)
	go func() { done <- Run(ctx, o) }()
	t.Cleanup(stop)
	return stop, done
}

func statusOK(c *http.Client, url string) bool {
	resp, err := c.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func countStopped(t *testing.T, db string) int { return countEvents(t, db, "gateway.stopped") }

func countEvents(t *testing.T, db, typ string) int {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	n := 0
	_, err = st.Verify(context.Background(), func(r store.Record) error {
		if r.Event.Type == typ {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestManagedModeServesAPIAndUIAndDrains(t *testing.T) {
	dir := t.TempDir()
	api, ui := freePort(t), freePort(t)
	ready := make(chan string, 1)
	stop, done := startRun(t, Options{Dir: dir, APIPort: api, UIPort: ui, UI: true, OnReady: func(u, _ string) { ready <- u }})
	var uiURL string
	select {
	case uiURL = <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		t.Fatal("not ready")
	}
	ca, err := os.ReadFile(filepath.Join(dir, "pki", "ca.crt"))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	apiURL := "https://127.0.0.1:" + strconv.Itoa(api) + "/healthz"
	waitFor(t, "healthz", func() bool { return statusOK(client, apiURL) })
	if !statusOK(http.DefaultClient, uiURL+"/") {
		t.Fatal("ui listener does not serve /")
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := countStopped(t, filepath.Join(dir, "gateway.db")); n != 1 {
		t.Fatalf("gateway.stopped events: %d", n)
	}
}

func TestFileModeStartsWithoutUIListener(t *testing.T) {
	dir := t.TempDir()
	api := freePort(t)
	db := filepath.Join(dir, "gateway.db")
	raw, _ := json.Marshal(map[string]any{
		"listen":   "127.0.0.1:" + strconv.Itoa(api),
		"database": db,
		"keys":     []map[string]string{{"id": "first-app", "sha256": "0000000000000000000000000000000000000000000000000000000000000000"}},
		"nodes": []map[string]any{{
			"id":             "n1",
			"url":            "http://127.0.0.1:1",
			"model":          "m",
			"upstream_model": "m",
			"revision":       "r1",
			"capacity":       1,
		}},
	})
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	stop, done := startRun(t, Options{ConfigPath: path})
	url := "http://127.0.0.1:" + strconv.Itoa(api) + "/healthz"
	waitFor(t, "healthz", func() bool { return statusOK(http.DefaultClient, url) })
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := countStopped(t, db); n != 1 {
		t.Fatalf("gateway.stopped events: %d", n)
	}
}

func TestBusyPortLeavesNoStartedEvent(t *testing.T) {
	dir := t.TempDir()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	_, done := startRun(t, Options{Dir: dir, APIPort: port})
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("expected a listen error")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not fail")
	}
	db := filepath.Join(dir, "gateway.db")
	if n := countEvents(t, db, "gateway.started"); n != 0 {
		t.Fatalf("gateway.started events: %d", n)
	}
}
