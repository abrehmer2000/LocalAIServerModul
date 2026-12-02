package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"localaiserver/internal/gguf"
	"localaiserver/internal/management"
)

// localFile measures the operator-chosen GGUF file once per (path, size, mtime) so the report can offer its hash for approval.
type localFile struct {
	mu      sync.Mutex
	key     string
	cancel  context.CancelFunc
	done    chan struct{}
	size    int64
	sum     string
	err     string
	checked atomic.Int64
}

// overlay adds the measurement of path to r and starts it when the file is new or changed.
func (l *localFile) overlay(path string, r *management.Report) {
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil || !info.Mode().IsRegular() {
		r.LocalName, r.LocalError = filepath.Base(path), management.ErrLocalUnreadable
		return
	}
	if key := fmt.Sprintf("%s|%d|%d", path, info.Size(), info.ModTime().UnixNano()); key != l.key {
		l.restartLocked(key, path, info.Size())
	}
	r.LocalName, r.LocalSize, r.LocalSHA256, r.LocalError = filepath.Base(path), l.size, l.sum, l.err
	if l.sum == "" && l.err == "" {
		r.LocalChecked = l.checked.Load()
	}
}

// restartLocked cancels a running measurement and begins one for the new file; l.mu must be held.
func (l *localFile) restartLocked(key, path string, size int64) {
	if l.cancel != nil {
		l.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	l.key, l.cancel, l.done, l.size, l.sum, l.err = key, cancel, done, size, "", ""
	l.checked.Store(0)
	go func() {
		defer close(done)
		sum, code := l.measure(ctx, path)
		if ctx.Err() != nil {
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.key == key {
			l.sum, l.err = sum, code
		}
	}()
}

// measure validates the file with the bounded GGUF reader, then hashes it while counting progress.
func (l *localFile) measure(ctx context.Context, path string) (string, string) {
	if _, err := gguf.ReadFile(path); err != nil {
		return "", management.ErrLocalInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return "", management.ErrLocalUnreadable
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for ctx.Err() == nil {
		n, e := f.Read(buf)
		h.Write(buf[:n])
		l.checked.Add(int64(n))
		if e == io.EOF {
			return hex.EncodeToString(h.Sum(nil)), ""
		}
		if e != nil {
			return "", management.ErrLocalUnreadable
		}
	}
	return "", ""
}

// stop cancels a running measurement and waits for it.
func (l *localFile) stop() {
	l.mu.Lock()
	cancel, done := l.cancel, l.done
	l.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// checkModel validates path with the bounded GGUF reader unless a test seam replaced it.
func (m *ModelManager) checkModel(path string) error {
	if m.modelCheck != nil {
		return m.modelCheck(path)
	}
	_, err := gguf.ReadFile(path)
	return err
}
