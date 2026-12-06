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
	"time"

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

	// The verified private copy: the original may vanish without the report calling the file unusable.
	verPath, verSHA string
	verSize         int64

	pmu sync.Mutex // guards pc only; never held while touching the file
	pc  probeCache
}

// probeTTL and probeTimeout keep a hanging network path from blocking the heartbeat: the file is looked at every
// probeTTL in the background, and only the very first look waits, at most probeTimeout. Without that short wait the
// first report would carry no file fields and the central would refuse the operator's start as "not ready".
var (
	probeTTL     = 30 * time.Second
	probeTimeout = 2 * time.Second
)

type probeCache struct {
	path          string
	have, running bool
	at            time.Time
	info          os.FileInfo
	ok            bool
	done          chan struct{}
}

// probe returns the cached usableGGUF result of path and starts a background refresh when it is older than probeTTL.
// known is false only if the first look did not finish within probeTimeout.
func (l *localFile) probe(path string) (info os.FileInfo, ok, known bool) {
	l.pmu.Lock()
	if l.pc.path != path {
		l.pc = probeCache{path: path}
	}
	if !l.pc.running && (!l.pc.have || time.Since(l.pc.at) > probeTTL) {
		l.pc.running, l.pc.done = true, make(chan struct{})
		go l.runProbe(path, l.pc.done)
	}
	have, done := l.pc.have, l.pc.done
	l.pmu.Unlock()
	if !have {
		select {
		case <-done:
		case <-time.After(probeTimeout):
		}
	}
	l.pmu.Lock()
	defer l.pmu.Unlock()
	if l.pc.path != path {
		return nil, false, false
	}
	return l.pc.info, l.pc.ok, l.pc.have
}

func (l *localFile) runProbe(path string, done chan struct{}) {
	defer close(done)
	info, ok := usableGGUF(path)
	l.pmu.Lock()
	defer l.pmu.Unlock()
	if l.pc.path == path {
		l.pc.info, l.pc.ok, l.pc.have, l.pc.at, l.pc.running = info, ok, true, time.Now(), false
	}
}

// markVerified remembers that the private copy of path with this hash is verified.
func (l *localFile) markVerified(path, sha string, size int64) {
	l.mu.Lock()
	l.verPath, l.verSHA, l.verSize = path, sha, size
	l.mu.Unlock()
}

// overlay adds the measurement of path to r and starts it when the file is new or changed.
func (l *localFile) overlay(path string, r *management.Report) {
	if path == "" {
		return
	}
	info, ok, known := l.probe(path)
	if !known {
		return // first look hangs (network share): report nothing rather than block the heartbeat
	}
	if !ok {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.verPath == path { // the copy runs; the original may be deleted or on a share that is gone
			r.LocalName, r.LocalSize, r.LocalSHA256, r.LocalCopyVerified = filepath.Base(path), l.verSize, l.verSHA, true
			return
		}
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
	r.LocalCopyVerified = l.verPath == path && l.sum == l.verSHA
}

// source is the operator's file while it is copied.
type source interface {
	io.ReadCloser
	Stat() (os.FileInfo, error)
}

// openRegular opens path without following a final symlink and only if it is a regular file.
func openRegular(path string) (source, error) {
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

// copyCancelled is copyWatched's result when the plan was cancelled; it is no failure to report.
const copyCancelled = "cancelled"

// copyLocal makes the operator's GGUF available as the verified private copy dest. The copy is hashed in the same
// pass, so the engine loads exactly the approved bytes even if the original is swapped or deleted afterwards.
// It fails the plan itself.
func (m *ModelManager) copyLocal(ctx context.Context, p management.Plan, dest string) bool {
	if verifiedCopy(dest, p.Model.Size) || m.rehashCopy(ctx, p, dest) {
		m.local.markVerified(m.ExistingModel, p.Model.SHA256, p.Model.Size)
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	if free, e := m.spaceLeft(); e == nil && free < uint64(p.Model.Size) {
		m.fail(p, management.ErrLocalCopyNoSpace, 0, "")
		return false
	}
	m.store.setInflight(m, p.Model.Size)
	defer m.store.setInflight(m, 0)
	switch code := m.copyWatched(ctx, p, dest); code {
	case "":
	case copyCancelled:
		return false
	default:
		m.fail(p, code, 0, "")
		return false
	}
	if m.checkModel(dest) != nil { // the engine only ever sees files the bounded reader accepts as GGUF
		_ = os.Remove(dest)
		m.fail(p, management.ErrInvalidModel, 0, "")
		return false
	}
	if writeMarker(dest) != nil {
		m.fail(p, management.ErrLocalCopyFailed, 0, "")
		return false
	}
	m.local.markVerified(m.ExistingModel, p.Model.SHA256, p.Model.Size)
	return true
}

// rehashCopy accepts a complete dest without marker (older agent version or a download of the same file) only
// after hashing it, and marks it; a wrong file is removed.
func (m *ModelManager) rehashCopy(ctx context.Context, p management.Plan, dest string) bool {
	if info, err := os.Stat(dest); err != nil || info.Size() != p.Model.Size {
		return false
	}
	m.update(p.Generation, stateUpdate{State: management.StateVerifying, Total: p.Model.Size})
	if h, err := fileHash(ctx, dest); err == nil && h == p.Model.SHA256 {
		return writeMarker(dest) == nil
	}
	if ctx.Err() == nil {
		_ = os.Remove(dest)
	}
	return false
}

// copyWatched runs copyFile and reports its progress as state "copying". The copy gets no deadline of its own, but
// a read or write without progress for policy.DownloadStall (a hanging network share) ends it with a clear code.
func (m *ModelManager) copyWatched(ctx context.Context, p management.Plan, dest string) string {
	m.update(p.Generation, stateUpdate{State: management.StateCopying, Total: p.Model.Size})
	cctx, cancel := context.WithCancel(ctx)
	defer cancel() // also stops an abandoned copy at its next chunk
	var done atomic.Int64
	result := make(chan string, 1)
	go func() { result <- m.copyFile(cctx, p.Model, dest, &done) }()
	tick := time.NewTicker(min(max(m.policy.DownloadStall/10, time.Millisecond), 500*time.Millisecond))
	defer tick.Stop()
	last, lastChange := int64(0), time.Now()
	for {
		select {
		case code := <-result:
			return code
		case <-ctx.Done():
			return copyCancelled
		case <-tick.C:
			if n := done.Load(); n != last {
				last, lastChange = n, time.Now()
				m.store.setInflight(m, p.Model.Size-n)
				m.update(p.Generation, stateUpdate{State: management.StateCopying, Downloaded: n, Total: p.Model.Size})
			} else if time.Since(lastChange) > m.policy.DownloadStall {
				return management.ErrLocalCopyStalled
			}
		}
	}
}

// copyFile writes the operator's file to dest through a synced temporary file and returns an error code, "" on
// success. The hash and size must match the plan before the rename makes the copy visible.
func (m *ModelManager) copyFile(ctx context.Context, spec management.Model, dest string, done *atomic.Int64) string {
	open := openRegular
	if m.openSource != nil {
		open = m.openSource
	}
	src, err := open(m.ExistingModel)
	if err != nil {
		return management.ErrInvalidModel
	}
	defer src.Close()
	if info, e := src.Stat(); e != nil || info.Size() != spec.Size {
		return management.ErrHashMismatch
	}
	tmp, err := os.CreateTemp(m.dir, "local-*.part")
	if err != nil {
		return copyWriteCode(err)
	}
	defer os.Remove(tmp.Name()) // no-op after the rename; runs after the Close below
	defer tmp.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return copyCancelled
		}
		n, rerr := src.Read(buf)
		h.Write(buf[:n])
		if _, werr := tmp.Write(buf[:n]); werr != nil {
			return copyWriteCode(werr)
		}
		done.Add(int64(n))
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return management.ErrLocalCopyFailed
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != spec.SHA256 || done.Load() != spec.Size {
		return management.ErrHashMismatch
	}
	// Without the sync a power loss after the rename can leave a file of the right size and wrong content.
	if ctx.Err() != nil {
		return copyCancelled
	}
	if tmp.Sync() != nil || tmp.Close() != nil {
		return management.ErrLocalCopyFailed
	}
	if os.Rename(tmp.Name(), dest) != nil || syncDir(m.dir) != nil {
		return management.ErrLocalCopyFailed
	}
	return ""
}

// copyWriteCode maps a write error of the copy: a full disk is its own code, everything else is a failed copy.
func copyWriteCode(err error) string {
	if isDiskFull(err) {
		return management.ErrLocalCopyNoSpace
	}
	return management.ErrLocalCopyFailed
}
