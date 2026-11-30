// Package download fetches files over HTTPS and keeps them only if their
// size and SHA-256 checksum match the values pinned in the repository.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// ErrChecksumMismatch means the received bytes differ from the pinned ones.
var ErrChecksumMismatch = errors.New("checksum mismatch")

// Expected describes the file the repository pins.
type Expected struct {
	SHA256 string // lowercase hex
	Size   int64  // exact size in bytes
}

// Progress is called while a download runs, with bytes received so far.
type Progress func(received int64)

// NewClient returns a client that refuses plain HTTP, also on redirects
// (release downloads are redirected to a storage host).
func NewClient() *http.Client {
	// Start from the default transport for its proxy support and dial
	// timeouts. There is no overall timeout: large files may take long, and
	// the caller's context cancels a download.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	return &http.Client{Transport: transport, CheckRedirect: requireHTTPS}
}

func requireHTTPS(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("redirect to non-HTTPS URL %s refused", req.URL.Redacted())
	}
	return nil
}

// File downloads rawURL to dest. The data goes to dest+".partial" first and
// is renamed only after size and checksum matched, so dest never holds an
// unverified file.
func File(ctx context.Context, client *http.Client, rawURL, dest string, want Expected, progress Progress) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return fmt.Errorf("refusing to download from %q: HTTPS required", rawURL)
	}
	partial := dest + ".partial"
	if err := fetch(ctx, client, u.String(), partial, want, progress); err != nil {
		os.Remove(partial)
		return err
	}
	return os.Rename(partial, dest)
}

func fetch(ctx context.Context, client *http.Client, rawURL, partial string, want Expected, progress Progress) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", displayURL(rawURL), resp.Status)
	}

	f, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	hash := sha256.New()
	counter := &counter{progress: progress}
	// Reading one byte past the pinned size detects oversized responses
	// without writing more than that to disk.
	n, err := io.Copy(io.MultiWriter(f, hash, counter), io.LimitReader(resp.Body, want.Size+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != want.Size {
		return fmt.Errorf("%w: %s has %d bytes, want %d", ErrChecksumMismatch, displayURL(rawURL), n, want.Size)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want.SHA256 {
		return fmt.Errorf("%w: %s", ErrChecksumMismatch, displayURL(rawURL))
	}
	return nil
}

// Verify reports whether the file at path matches want. A file kept by File
// matches unless something changed it afterwards.
func Verify(path string, want Expected) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, want.Size+1))
	if err != nil {
		return err
	}
	if n != want.Size || hex.EncodeToString(hash.Sum(nil)) != want.SHA256 {
		return fmt.Errorf("%w: %s", ErrChecksumMismatch, path)
	}
	return nil
}

// displayURL shortens a URL for messages to its host and path.
func displayURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	return parsed.Host + parsed.Path
}

type counter struct {
	received int64
	progress Progress
}

func (c *counter) Write(p []byte) (int, error) {
	c.received += int64(len(p))
	if c.progress != nil {
		c.progress(c.received)
	}
	return len(p), nil
}
