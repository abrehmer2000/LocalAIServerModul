package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"localaiserver/internal/catalog"
	"localaiserver/internal/management"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResumedDownloadVerifiedAndCorruptionRejected(t *testing.T) {
	body := []byte("test model fixture, not model weights")
	hash := sha256.Sum256(body)
	spec := management.Model{
		ID:         catalog.DefaultAlias,
		Repository: catalog.Default().Repository,
		Filename:   catalog.Default().Filename,
		Commit:     strings.Repeat("a", 40),
		SHA256:     hex.EncodeToString(hash[:]),
		Size:       int64(len(body)),
	}
	dir := t.TempDir()
	path := filepath.Join(dir, spec.SHA256+".gguf")
	if e := os.WriteFile(path+".part", body[:5], 0600); e != nil {
		t.Fatal(e)
	}
	m := NewModelManager(dir, "", "http://127.0.0.1:8082", spec.ID, 1, withClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (
		*http.Response,
		error,
	) {
		if r.Header.Get("Range") == "" { // fresh full download after the corrupt installed file was removed
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
		if r.Header.Get("Range") != "bytes=5-" {
			t.Error("missing resume")
		}
		return &http.Response{
			StatusCode: 206,
			Header:     http.Header{"Content-Range": []string{fmt.Sprintf("bytes 5-%d/%d", len(body)-1, len(body))}},
			Body:       io.NopCloser(bytes.NewReader(body[5:])),
		}, nil
	})}))
	m.report.Generation = "one"
	p := management.Plan{Generation: "one", Action: "download", Model: spec}
	if err := m.download(context.Background(), p, path); err != nil {
		t.Fatal(err)
	}
	actual, _ := os.ReadFile(path)
	if !bytes.Equal(actual, body) {
		t.Fatal("download mismatch")
	}
	if _, e := os.Stat(path + ".part"); !os.IsNotExist(e) {
		t.Fatal("partial file not atomically activated")
	}
	corrupt := bytes.Repeat([]byte("x"), len(body))
	os.WriteFile(path, corrupt, 0600)
	if err := m.download(context.Background(), p, path); err != nil {
		t.Fatalf("corrupt installed model not re-downloaded: %v", err)
	}
	if actual, _ := os.ReadFile(path); !bytes.Equal(actual, body) {
		t.Fatal("corrupt installed model not replaced")
	}
	os.WriteFile(path, corrupt, 0600)
	os.Remove(path)
	os.Remove(path)
	os.WriteFile(path+".part", corrupt, 0600)
	if err := m.download(context.Background(), p, path); err == nil || err.Error() != "hash_mismatch" {
		t.Fatal("corrupt partial model accepted")
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("corrupt model activated")
	}
	if _, e := os.Stat(path + ".part"); !os.IsNotExist(e) {
		t.Fatal("corrupt partial retained")
	}
}

func TestRejectArbitraryModelSourcesAndRedirects(t *testing.T) {
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", catalog.DefaultAlias, 1)
	req, _ := http.NewRequest("GET", "http://127.0.0.1/metadata", nil)
	if m.client.CheckRedirect(req, nil) == nil {
		t.Fatal("unsafe redirect allowed")
	}
	spec := management.Model{ID: catalog.DefaultAlias, Repository: "attacker/model", Filename: "../../escape"}
	m.report.Generation = "bad"
	m.execute(context.Background(), management.Plan{Generation: "bad", Action: "download", Model: spec})
	if m.Report().Error != "invalid_model" {
		t.Fatal("unapproved model accepted")
	}
}

func TestExistingModelIsCopiedAndVerified(t *testing.T) {
	body := []byte("already downloaded model fixture")
	hash := sha256.Sum256(body)
	root := t.TempDir()
	existing := filepath.Join(root, "operator-model.gguf")
	if err := os.WriteFile(existing, body, 0600); err != nil {
		t.Fatal(err)
	}
	spec := management.Model{
		ID:         catalog.DefaultAlias,
		Repository: catalog.Default().Repository,
		Filename:   catalog.Default().Filename,
		Commit:     strings.Repeat("a", 40),
		SHA256:     hex.EncodeToString(hash[:]),
		Size:       int64(len(body)),
	}
	dir := filepath.Join(root, "managed-models")
	m := NewModelManager(dir, "", "http://127.0.0.1:8082", spec.ID, 1, withClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (
		*http.Response,
		error,
	) {
		t.Error("existing model downloaded again")
		return nil, fmt.Errorf("unexpected download")
	})}))
	m.ExistingModel = existing
	m.modelCheck = func(string) error { return nil }
	m.report.Generation = "reuse"
	p := management.Plan{Generation: "reuse", Action: "download", Model: spec}
	m.execute(context.Background(), p)
	if m.Report().State != management.StateDownloaded {
		t.Fatal(m.Report())
	}
	served := filepath.Join(dir, spec.SHA256+".gguf")
	if got, err := os.ReadFile(served); err != nil || !bytes.Equal(got, body) {
		t.Fatal("approved file was not copied into the private folder")
	}
	// Swapping the original after approval changes nothing: the copy is served.
	bad := bytes.Repeat([]byte("x"), len(body))
	os.WriteFile(existing, bad, 0600)
	if path, ok := m.prepareModel(context.Background(), p); !ok || path != served {
		t.Fatal("copy not served after the original was swapped")
	}
	// A file that never matched the approved hash is refused and leaves no copy.
	os.Remove(served)
	m.execute(context.Background(), p)
	if m.Report().Error != "hash_mismatch" {
		t.Fatal("corrupt imported model accepted")
	}
	if _, err := os.Stat(served); err == nil {
		t.Fatal("unapproved content was copied")
	}
	link := filepath.Join(root, "link.gguf")
	if os.Symlink(existing, link) == nil {
		m.ExistingModel = link
		m.execute(context.Background(), p)
		if m.Report().Error != "invalid_model" {
			t.Fatal("symlink accepted")
		}
	}
	actual, err := os.ReadFile(existing)
	if err != nil || !bytes.Equal(actual, bad) {
		t.Fatal("operator-owned file changed")
	}
}

func TestPortInUseChecksEveryInstancePort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	// The listener sits on the second instance's port (base + 1).
	base := fmt.Sprintf("http://127.0.0.1:%d", port-1)
	if portInUse(base, 1) {
		t.Skip("base port unexpectedly in use on this host")
	}
	if !portInUse(base, 2) {
		t.Fatal("collision on instance port base+1 not detected")
	}
}

func TestIsDiskFull(t *testing.T) {
	if !isDiskFull(&os.PathError{Op: "write", Err: syscall.ENOSPC}) {
		t.Error("ENOSPC not disk full")
	}
	if isDiskFull(&os.PathError{Op: "write", Err: syscall.EIO}) || isDiskFull(io.ErrShortWrite) {
		t.Error("other I/O error classified as disk full")
	}
}
