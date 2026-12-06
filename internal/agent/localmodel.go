package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	info, ok := usableGGUF(path)
	if !ok {
		// One code for every failure and no name or size: the report must not tell about other files of the node.
		r.LocalError = management.ErrLocalUnusable
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if key := fmt.Sprintf("%s|%d|%d", path, info.Size(), info.ModTime().UnixNano()); key != l.key {
		l.restartLocked(key, path, info.Size())
	}
	r.LocalName, r.LocalSize, r.LocalSHA256, r.LocalError = filepath.Base(path), l.size, l.sum, l.err
	if l.sum == "" && l.err == "" {
		r.LocalChecked = l.checked.Load()
	}
}

// openRegular opens path without following a final symlink and only if it is a regular file.
func openRegular(path string) (*os.File, error) {
	link, err := os.Lstat(path)
	if err != nil || !link.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if info, e := f.Stat(); e != nil || !os.SameFile(link, info) { // swapped between Lstat and Open
		f.Close()
		return nil, errors.New("file changed while opening")
	}
	return f, nil
}

// usableGGUF reports whether path is a regular *.gguf file that starts with the GGUF magic bytes.
func usableGGUF(path string) (os.FileInfo, bool) {
	if !strings.EqualFold(filepath.Ext(path), ".gguf") {
		return nil, false
	}
	f, err := openRegular(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	head := make([]byte, 4)
	if _, err = io.ReadFull(f, head); err != nil || string(head) != "GGUF" {
		return nil, false
	}
	info, err := f.Stat()
	return info, err == nil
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

// copyLocal copies the operator's GGUF into the private models folder and hashes it in the same pass, so the file
// the engine loads is exactly the approved one even if the original is swapped afterwards. It fails the plan itself.
func (m *ModelManager) copyLocal(ctx context.Context, p management.Plan, dest string) bool {
	if info, err := os.Stat(dest); err == nil && info.Size() == p.Model.Size {
		return true // copied and verified by an earlier run; the folder is private
	}
	src, err := openRegular(m.ExistingModel)
	if err != nil {
		m.fail(p, management.ErrInvalidModel, 0, "")
		return false
	}
	defer src.Close()
	if info, e := src.Stat(); e != nil || info.Size() != p.Model.Size {
		m.fail(p, management.ErrHashMismatch, 0, "")
		return false
	}
	if free, e := freeSpace(m.dir); e == nil && free < uint64(p.Model.Size) {
		m.fail(p, management.ErrLocalCopyNoSpace, 0, "")
		return false
	}
	code := m.copyHashed(ctx, p, src, dest)
	if code != "" {
		if ctx.Err() == nil {
			m.fail(p, code, 0, "")
		}
		return false
	}
	if m.checkModel(dest) != nil { // the engine only ever sees files the bounded reader accepts as GGUF
		_ = os.Remove(dest)
		m.fail(p, management.ErrInvalidModel, 0, "")
		return false
	}
	return true
}

// copyHashed writes src to dest through a temporary file and returns an error code, "" when the hash matches.
func (m *ModelManager) copyHashed(ctx context.Context, p management.Plan, src io.Reader, dest string) string {
	tmp, err := os.CreateTemp(m.dir, "local-*.part")
	if err != nil {
		return management.ErrDiskFull
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	for {
		if ctx.Err() != nil {
			tmp.Close()
			return management.ErrHashMismatch
		}
		n, rerr := src.Read(buf)
		h.Write(buf[:n])
		if _, werr := tmp.Write(buf[:n]); werr != nil {
			tmp.Close()
			if isDiskFull(werr) {
				return management.ErrLocalCopyNoSpace
			}
			return management.ErrDiskFull
		}
		done += int64(n)
		m.update(p.Generation, stateUpdate{State: management.StateVerifying, Downloaded: done, Total: p.Model.Size})
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			tmp.Close()
			return management.ErrInvalidModel
		}
	}
	if tmp.Close() != nil {
		return management.ErrDiskFull
	}
	if hex.EncodeToString(h.Sum(nil)) != p.Model.SHA256 || done != p.Model.Size {
		return management.ErrHashMismatch
	}
	if os.Rename(tmp.Name(), dest) != nil {
		return management.ErrDiskFull
	}
	return ""
}
