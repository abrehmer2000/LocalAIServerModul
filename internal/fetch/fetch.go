// Package fetch downloads one file over HTTP with resume, stall detection and SHA-256 verification.
package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Failure kinds. The messages equal the agent report error codes.
var (
	ErrHashMismatch = errors.New("hash_mismatch")
	ErrStalled      = errors.New("download_stalled")
	ErrDiskFull     = errors.New("disk_full")
	ErrFailed       = errors.New("download_failed")
)

// diskReserve is kept free on top of the bytes still to download, so a full download cannot starve the system.
const diskReserve = 256 << 20

// Request describes one verified download.
type Request struct {
	Client *http.Client
	URL    string
	Size   int64
	// SHA256 is the expected lowercase hex digest, checked before Dest becomes visible.
	SHA256 string
	Dest   string
	// Stall aborts the transfer when no byte arrives for this long; zero disables it.
	Stall time.Duration
	// AllowedHosts limits redirects; an entry starting with "." matches subdomains. Empty means the request host only.
	AllowedHosts []string
	Progress     func(done, total int64)
	// Verifying is called before the digest of the complete file is computed.
	Verifying func(done, total int64)
	// FreeSpace and IsDiskFull are platform hooks; nil disables the pre-check or the write-error mapping.
	FreeSpace  func(dir string) (uint64, error)
	IsDiskFull func(error) bool
}

// File downloads r.URL to r.Dest+".part" (resuming it), verifies size and SHA-256 and renames it to r.Dest.
// On a hash mismatch only the partial file is removed; an existing Dest is never touched.
func File(ctx context.Context, r Request) error {
	if r.Size <= 0 || !secureURL(r.URL) {
		return ErrFailed
	}
	part := r.Dest + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	offset, err := resumeOffset(f, r.Size)
	if err != nil {
		return err
	}
	if r.FreeSpace != nil {
		if free, e := r.FreeSpace(filepath.Dir(r.Dest)); e == nil && free < uint64(r.Size-offset)+diskReserve {
			return ErrDiskFull
		}
	}
	if offset < r.Size {
		if offset, err = transfer(ctx, r, f, offset); err != nil {
			return err
		}
	}
	if offset != r.Size {
		return ErrFailed
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return verifyAndActivate(ctx, r, part)
}

// secureURL accepts https only; plain http is tolerated for loopback so tests can serve files without TLS.
func secureURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))
}

// resumeOffset returns the usable size of the partial file; an oversized one is discarded.
func resumeOffset(f *os.File, size int64) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() > size {
		return 0, f.Truncate(0)
	}
	return info.Size(), nil
}

func verifyAndActivate(ctx context.Context, r Request, part string) error {
	if r.Verifying != nil {
		r.Verifying(r.Size, r.Size)
	}
	hash, err := Hash(ctx, part)
	if err != nil {
		return err
	}
	if hash != r.SHA256 {
		os.Remove(part)
		return ErrHashMismatch
	}
	return os.Rename(part, r.Dest)
}

// Hash returns the hex SHA-256 of a file and honours ctx.
func Hash(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, e := f.Read(buf)
		h.Write(buf[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", e
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// RedirectPolicy allows redirects only to allowed hosts (see Request.AllowedHosts; origin is the request host used when
// allowed is empty), never downgrading from HTTPS to HTTP.
func RedirectPolicy(origin string, allowed []string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		host := req.URL.Hostname()
		if len(via) > 8 || (len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https") || !hostAllowed(host, origin, allowed) {
			return errors.New("download_redirect_rejected")
		}
		return nil
	}
}

func hostAllowed(host, origin string, allowed []string) bool {
	if len(allowed) == 0 {
		return host == origin
	}
	for _, a := range allowed {
		if host == a || (strings.HasPrefix(a, ".") && strings.HasSuffix(host, a)) {
			return true
		}
	}
	return false
}

// transfer streams the remaining bytes into f starting at offset and returns the new offset.
func transfer(ctx context.Context, r Request, f *os.File, offset int64) (int64, error) {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stalled atomic.Bool
	var watchdog *time.Timer
	if r.Stall > 0 {
		watchdog = time.AfterFunc(r.Stall, func() { stalled.Store(true); cancel() })
		defer watchdog.Stop()
	}
	resp, err := open(reqCtx, r, offset)
	if err != nil {
		return offset, mapNetErr(ctx, &stalled, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 200 {
		offset = 0
		if err = f.Truncate(0); err != nil {
			return offset, err
		}
	} else if resp.StatusCode != 206 || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
		return offset, ErrFailed
	}
	if _, err = f.Seek(offset, 0); err != nil {
		return offset, err
	}
	offset, err = copyBody(ctx, r, f, resp.Body, offset, watchdog)
	return offset, mapNetErr(ctx, &stalled, err)
}

func open(ctx context.Context, r Request, offset int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", r.URL, nil)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	client := *r.Client
	client.CheckRedirect = RedirectPolicy(req.URL.Hostname(), r.AllowedHosts)
	return client.Do(req)
}

// mapNetErr turns a watchdog cancellation into ErrStalled; sentinel errors pass through unchanged.
func mapNetErr(ctx context.Context, stalled *atomic.Bool, err error) error {
	if err != nil && stalled.Load() && ctx.Err() == nil {
		return ErrStalled
	}
	return err
}

// writeFailure maps a failed disk write to the fixed fetch error codes.
func writeFailure(r Request, err error) error {
	if r.IsDiskFull != nil && r.IsDiskFull(err) {
		return ErrDiskFull
	}
	return ErrFailed
}

func copyBody(ctx context.Context, r Request, f *os.File, body io.Reader, offset int64, watchdog *time.Timer) (int64, error) {
	buf := make([]byte, 1<<20)
	var last time.Time
	report := func() {
		if r.Progress != nil {
			r.Progress(offset, r.Size)
		}
	}
	report()
	for {
		n, err := body.Read(buf)
		if offset+int64(n) > r.Size {
			return offset, ErrFailed
		}
		if n > 0 {
			if watchdog != nil {
				watchdog.Reset(r.Stall)
			}
			written, we := f.Write(buf[:n])
			offset += int64(written)
			if we != nil {
				return offset, writeFailure(r, we)
			}
		}
		if time.Since(last) > 250*time.Millisecond {
			report()
			last = time.Now()
		}
		if err == io.EOF {
			return offset, nil
		}
		if err != nil {
			return offset, err
		}
		if ctx.Err() != nil {
			return offset, ctx.Err()
		}
	}
}
