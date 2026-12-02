package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileRejectsInsecureURLAndEmptySize(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]Request{
		"plain http remote": {URL: "http://example.com/a", Size: 1},
		"ftp":               {URL: "ftp://example.com/a", Size: 1},
		"zero size":         {URL: "https://example.com/a", Size: 0},
		"negative size":     {URL: "https://example.com/a", Size: -1},
	} {
		r.Dest = filepath.Join(t.TempDir(), "f")
		if err := File(context.Background(), r); !errors.Is(err, ErrFailed) {
			t.Errorf("%s: err = %v, want ErrFailed", name, err)
		}
	}
}

var body = []byte("0123456789abcdef-fixture-bytes")

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func serveRanged(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Range") == "" {
		w.Write(body)
		return
	}
	var from int
	fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &from)
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(body)-1, len(body)))
	w.WriteHeader(http.StatusPartialContent)
	w.Write(body[from:])
}

func request(srv *httptest.Server, dest string) Request {
	return Request{Client: srv.Client(), URL: srv.URL + "/f", Size: int64(len(body)), SHA256: sum(body), Dest: dest}
}

func TestResumeAfterPartial(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(serveRanged))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "m.gguf")
	if err := os.WriteFile(dest+".part", body[:7], 0600); err != nil {
		t.Fatal(err)
	}
	if err := File(context.Background(), request(srv, dest)); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(body) {
		t.Fatal("content mismatch")
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatal("part file left behind")
	}
}

func TestHashMismatchKeepsActiveFile(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(serveRanged))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "m.gguf")
	if err := os.WriteFile(dest, []byte("active"), 0600); err != nil {
		t.Fatal(err)
	}
	r := request(srv, dest)
	r.SHA256 = sum([]byte("other"))
	if err := File(context.Background(), r); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("err = %v", err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "active" {
		t.Fatal("active file touched")
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatal("corrupt part not removed")
	}
}

func TestStallAborts(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body[:4])
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	r := request(srv, filepath.Join(t.TempDir(), "m.gguf"))
	r.Stall = 100 * time.Millisecond
	if err := File(context.Background(), r); !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v", err)
	}
}

func TestRedirectToForeignHostRefused(t *testing.T) {
	t.Parallel()
	foreign := httptest.NewServer(http.HandlerFunc(serveRanged))
	defer foreign.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, foreign.URL+"/f", http.StatusFound)
	}))
	defer origin.Close()
	dest := filepath.Join(t.TempDir(), "m.gguf")
	r := request(origin, dest)
	// Both test servers listen on 127.0.0.1; a distinct allowlist entry makes the target foreign.
	r.AllowedHosts = []string{"cdn.example.invalid"}
	if err := File(context.Background(), r); err == nil {
		t.Fatal("foreign redirect followed")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("file activated")
	}
	r.AllowedHosts = []string{"127.0.0.1"}
	if err := File(context.Background(), r); err != nil {
		t.Fatalf("allowed redirect refused: %v", err)
	}
}

func TestDiskFullPrecheck(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(serveRanged))
	defer srv.Close()
	r := request(srv, filepath.Join(t.TempDir(), "m.gguf"))
	r.FreeSpace = func(string) (uint64, error) { return 0, nil }
	if err := File(context.Background(), r); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("err = %v", err)
	}
}
