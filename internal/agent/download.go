package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/fetch"
	"localaiserver/internal/management"
)

// Download failure kinds; fetch owns them and their messages double as report error codes.
var (
	errHashMismatch    = fetch.ErrHashMismatch
	errDiskFull        = fetch.ErrDiskFull
	errDownloadStalled = fetch.ErrStalled
)

// downloadHosts is the only redirect allowlist for model downloads (Hugging Face and its CDN).
var downloadHosts = []string{"huggingface.co", ".huggingface.co", ".hf.co"}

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
func fileHash(ctx context.Context, path string) (string, error) { return fetch.Hash(ctx, path) }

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
	total := spec.Size + projectorSize(spec) // one job, two parts: the progress bar covers model and projector
	if info, err := os.Stat(path); err == nil && info.Size() == spec.Size {
		if verifiedCopy(path, spec.Size) { // verified by an earlier download or copy: no rehash of many GB at every start
			return nil
		}
		m.update(gen, stateUpdate{State: management.StateVerifying, Downloaded: spec.Size, Total: total})
		h, e := fileHash(ctx, path)
		if e == nil && h == spec.SHA256 {
			_ = writeMarker(path) // best effort: without it the next start hashes again
			return nil
		}
		if e != nil {
			return errHashMismatch
		}
		// Complete file with a wrong hash: delete it and fall through to download it once more.
		// A mismatch of that fresh download is reported as hash_mismatch below.
		_ = os.Remove(path)
		_ = os.Remove(path + ".ok")
	}
	err := fetch.File(ctx, fetch.Request{
		Client:       m.client,
		URL:          catalog.DownloadURL(spec),
		Size:         spec.Size,
		SHA256:       spec.SHA256,
		Dest:         path,
		Stall:        m.policy.DownloadStall,
		AllowedHosts: downloadHosts,
		FreeSpace:    func(string) (uint64, error) { return m.spaceLeft() },
		IsDiskFull:   isDiskFull,
		Progress: func(done, _ int64) {
			m.store.setInflight(m, total-done)
			m.update(gen, stateUpdate{State: management.StateDownloading, Downloaded: done, Total: total})
		},
		Verifying: func(done, _ int64) {
			m.update(gen, stateUpdate{State: management.StateVerifying, Downloaded: done, Total: total})
		},
	})
	if err == nil {
		_ = writeMarker(path) // fetch verified the hash; the marker spares the next start a rehash
	}
	return err
}
