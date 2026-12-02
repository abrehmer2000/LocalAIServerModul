package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/management"
)

// Download failure kinds. The messages double as report error codes where one exists.
var (
	errHashMismatch    = errors.New(management.ErrHashMismatch)
	errDiskFull        = errors.New(management.ErrDiskFull)
	errDownloadFailed  = errors.New(management.ErrDownloadFailed)
	errDownloadStalled = errors.New(management.ErrDownloadStalled)
)

// downloadCode maps a download error to its report error code.
func downloadCode(err error) string {
	switch {
	case errors.Is(err, errHashMismatch):
		return management.ErrHashMismatch
	case errors.Is(err, errDiskFull):
		return management.ErrDiskFull
	case errors.Is(err, errDownloadStalled):
		return management.ErrDownloadStalled
	}
	return management.ErrDownloadFailed
}

// fileHash returns the hex SHA-256 of a file; it is the only hashing implementation and honours ctx.
func fileHash(ctx context.Context, path string) (string, error) {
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

// downloadWithRetry downloads the model, resuming the partial file, and retries stalls and network errors
// (DownloadRetries attempts). Integrity and disk errors, and cancellation, end it immediately.
func (m *ModelManager) downloadWithRetry(ctx context.Context, p management.Plan, path string) error {
	var err error
	for attempt := 1; attempt <= max(m.policy.DownloadRetries, 1); attempt++ {
		if err = m.download(ctx, p, path); err == nil || ctx.Err() != nil ||
			errors.Is(err, errHashMismatch) || errors.Is(err, errDiskFull) {
			return err
		}
		if attempt == m.policy.DownloadRetries {
			break
		}
		slog.Warn("model download interrupted, retrying", "code", downloadCode(err), "attempt", attempt)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.policy.DownloadBackoff(attempt)):
		}
	}
	return err
}

// download fetches the model into path, resuming path+".part", and verifies its SHA-256 before activating it.
// A transfer that receives no bytes for policy.DownloadStall is aborted with errDownloadStalled.
func (m *ModelManager) download(ctx context.Context, p management.Plan, path string) error {
	spec := p.Model
	gen := p.Generation
	if info, err := os.Stat(path); err == nil && info.Size() == spec.Size {
		m.update(gen, stateUpdate{State: management.StateVerifying, Downloaded: spec.Size, Total: spec.Size})
		h, e := fileHash(ctx, path)
		if e == nil && h == spec.SHA256 {
			return nil
		}
		if e != nil {
			return errHashMismatch
		}
		// Complete file with a wrong hash: delete it and fall through to download it once more.
		// A mismatch of that fresh download is reported as hash_mismatch below.
		_ = os.Remove(path)
	}
	part := path + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	offset := info.Size()
	if offset > spec.Size {
		if err = f.Truncate(0); err != nil {
			return err
		}
		offset = 0
	}
	if free, err := freeSpace(m.dir); err == nil && free < uint64(spec.Size-offset)+(256<<20) {
		return errDiskFull
	}
	if offset < spec.Size {
		if offset, err = m.transfer(ctx, p, f, offset); err != nil {
			return err
		}
	}
	if offset != spec.Size {
		return errDownloadFailed
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	m.update(gen, stateUpdate{State: management.StateVerifying, Downloaded: offset, Total: spec.Size})
	hash, err := fileHash(ctx, part)
	if err != nil {
		return err
	}
	if hash != spec.SHA256 {
		os.Remove(part)
		return errHashMismatch
	}
	return os.Rename(part, path)
}

// transfer streams the remaining bytes into f starting at offset and returns the new offset.
func (m *ModelManager) transfer(ctx context.Context, p management.Plan, f *os.File, offset int64) (int64, error) {
	spec := p.Model
	// The watchdog cancels the request when no byte arrives for DownloadStall.
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stalled atomic.Bool
	var watchdog *time.Timer
	if d := m.policy.DownloadStall; d > 0 {
		watchdog = time.AfterFunc(d, func() { stalled.Store(true); cancel() })
		defer watchdog.Stop()
	}
	fail := func(err error) (int64, error) {
		if stalled.Load() && ctx.Err() == nil {
			return offset, errDownloadStalled
		}
		return offset, err
	}
	req, err := http.NewRequestWithContext(reqCtx, "GET", catalog.DownloadURL(spec), nil)
	if err != nil {
		return offset, err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 200 {
		offset = 0
		if err = f.Truncate(0); err != nil {
			return offset, err
		}
	} else if resp.StatusCode != 206 || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
		return offset, errDownloadFailed
	}
	if _, err = f.Seek(offset, 0); err != nil {
		return offset, err
	}
	m.update(p.Generation, stateUpdate{State: management.StateDownloading, Downloaded: offset, Total: spec.Size})
	buf := make([]byte, 1<<20)
	last := time.Time{}
	for {
		n, e := resp.Body.Read(buf)
		if offset+int64(n) > spec.Size {
			return offset, errDownloadFailed
		}
		if n > 0 {
			if watchdog != nil {
				watchdog.Reset(m.policy.DownloadStall)
			}
			written, we := f.Write(buf[:n])
			if we != nil {
				if isDiskFull(we) {
					return offset, errDiskFull
				}
				return offset, errDownloadFailed
			}
			offset += int64(written)
		}
		if time.Since(last) > 250*time.Millisecond {
			m.update(p.Generation, stateUpdate{State: management.StateDownloading, Downloaded: offset, Total: spec.Size})
			last = time.Now()
		}
		if e == io.EOF {
			return offset, nil
		}
		if e != nil {
			return fail(e)
		}
		if ctx.Err() != nil {
			return offset, ctx.Err()
		}
	}
}
