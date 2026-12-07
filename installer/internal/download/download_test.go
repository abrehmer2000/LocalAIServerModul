package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const payload = "llama.cpp release archive"

func expected(body string) Expected {
	sum := sha256.Sum256([]byte(body))
	return Expected{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
}

// serve returns an HTTPS test server and a client that trusts it and that
// keeps NewClient's redirect policy.
func serve(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *http.Client) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.CheckRedirect = requireHTTPS
	return server, client
}

func TestFileKeepsVerifiedDownload(t *testing.T) {
	server, client := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(payload)) })
	dest := filepath.Join(t.TempDir(), "engine.zip")
	var last int64
	err := File(context.Background(), client, server.URL+"/engine.zip", dest, expected(payload), func(n int64) { last = n })
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(dest); string(data) != payload {
		t.Fatalf("content %q", data)
	}
	if last != int64(len(payload)) {
		t.Fatalf("progress ended at %d", last)
	}
	if _, err := os.Stat(dest + ".partial"); !os.IsNotExist(err) {
		t.Fatal("partial file left behind")
	}
}

func TestFileRejectsWrongContent(t *testing.T) {
	cases := map[string]string{
		"tampered":  strings.ToUpper(payload),
		"too long":  payload + "!",
		"too short": payload[:5],
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			server, client := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(body)) })
			dest := filepath.Join(t.TempDir(), "engine.zip")
			err := File(context.Background(), client, server.URL, dest, expected(payload), nil)
			if !errors.Is(err, ErrChecksumMismatch) {
				t.Fatalf("error %v, want ErrChecksumMismatch", err)
			}
			for _, p := range []string{dest, dest + ".partial"} {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Errorf("%s exists after a failed download", filepath.Base(p))
				}
			}
		})
	}
}

func TestFileRefusesPlainHTTP(t *testing.T) {
	err := File(context.Background(), NewClient(), "http://example.com/x.zip", filepath.Join(t.TempDir(), "x"), expected(payload), nil)
	if err == nil {
		t.Fatal("plain HTTP URL accepted")
	}
}

func TestFileRefusesRedirectToPlainHTTP(t *testing.T) {
	server, client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/x.zip", http.StatusFound)
	})
	err := File(context.Background(), client, server.URL, filepath.Join(t.TempDir(), "x"), expected(payload), nil)
	if err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatalf("error %v, want refused redirect", err)
	}
}

func TestFileReportsHTTPErrors(t *testing.T) {
	server, client := serve(t, func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	err := File(context.Background(), client, server.URL+"/missing", filepath.Join(t.TempDir(), "x"), expected(payload), nil)
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("error %v, want 404", err)
	}
}

func TestVerify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Verify(path, expected(payload)); err != nil {
		t.Fatalf("matching file: %v", err)
	}
	if err := Verify(path, expected(payload+"x")); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("changed file: %v", err)
	}
}
