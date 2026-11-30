package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/management"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ModelManager owns only its own process and files in its private model directory.
type ModelManager struct {
	ExistingModel              string
	mu                         sync.Mutex
	report                     management.Report
	cancel                     context.CancelFunc
	done                       chan struct{}
	dir, binary, engine, alias string
	capacity                   int // upper bound for automatically chosen slots when > 0
	client                     *http.Client
	hw                         Hardware
	detect                     func() Hardware
	run                        *engineRun
	stopWatch                  context.CancelFunc
	watchDone                  chan struct{}
}

// engineRun describes the engine process currently owned by execute.
type engineRun struct {
	profile    engine.Profile
	overrides  engine.Overrides
	modelBytes int64
	auto       bool // plan GPU mode is "auto": hardware changes may trigger a restart
	restart    bool // restart already requested for this process (at most once)
	cancel     context.CancelFunc
}

// redetectInterval is how often hardware is re-detected.
var redetectInterval = 60 * time.Second

func NewModelManager(dir, binary, engine, alias string, capacity int) *ModelManager {
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		host := req.URL.Hostname()
		if len(via) > 8 || req.URL.Scheme != "https" || !(host == "huggingface.co" || strings.HasSuffix(host, ".huggingface.co") || strings.HasSuffix(host, ".hf.co")) {
			return errors.New("download_redirect_rejected")
		}
		return nil
	}}
	hw := detectHardware()
	m := &ModelManager{dir: dir, binary: binary, engine: engine, alias: alias, capacity: capacity, client: client, hw: hw, detect: detectHardware,
		report: management.Report{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), GPU: hw.GPU, VRAMBytes: hw.VRAMBytes, RAMBytes: hw.RAMBytes, Backend: hw.Backend, State: "idle"}}
	watch, stop := context.WithCancel(context.Background())
	m.stopWatch, m.watchDone = stop, make(chan struct{})
	go func() {
		defer close(m.watchDone)
		t := time.NewTicker(redetectInterval)
		defer t.Stop()
		for {
			select {
			case <-watch.Done():
				return
			case <-t.C:
				m.redetect()
			}
		}
	}()
	return m
}

// redetect re-reads the hardware. A changed GPU/VRAM/RAM updates the report; if an
// engine started with GPU mode "auto" is running and the new automatic profile
// differs in backend or slots, the engine is restarted once with that profile.
// Hardware identical to the last observation does nothing, so there is no restart loop.
func (m *ModelManager) redetect() {
	h := m.detect()
	m.mu.Lock()
	defer m.mu.Unlock()
	if h == m.hw {
		return
	}
	m.hw = h
	m.report.GPU, m.report.VRAMBytes, m.report.RAMBytes = h.GPU, h.VRAMBytes, h.RAMBytes
	if m.report.State != "running" {
		m.report.Backend = h.Backend
	}
	if r := m.run; r != nil && r.auto && !r.restart {
		np := engine.Auto(h.Info(), r.modelBytes, r.overrides)
		if np.Backend != r.profile.Backend || np.Slots != r.profile.Slots {
			r.restart = true
			r.cancel()
		}
	}
}
func (m *ModelManager) Report() management.Report { m.mu.Lock(); defer m.mu.Unlock(); return m.report }
func (m *ModelManager) Close() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	if m.stopWatch != nil {
		m.stopWatch()
		<-m.watchDone
	}
	m.client.CloseIdleConnections()
}
func (m *ModelManager) update(gen, state, code string, downloaded, total int64, hash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.report.Generation != gen {
		return
	}
	m.report.State = state
	m.report.Error = code
	m.report.Downloaded = downloaded
	m.report.Total = total
	m.report.SHA256 = hash
	if state != "running" {
		// The measured engine profile is only valid while that engine process runs.
		m.report.Slots, m.report.CtxPerSlot, m.report.Backend, m.report.EngineVersion = 0, 0, "", ""
	}
}
func (m *ModelManager) Apply(ctx context.Context, p *management.Plan) {
	if p == nil {
		return
	}
	m.mu.Lock()
	if m.report.Generation == p.Generation {
		m.mu.Unlock()
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	previous := m.done
	work, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.done = make(chan struct{})
	done := m.done
	m.report.Generation = p.Generation
	m.report.Error = ""
	m.mu.Unlock()
	go func() {
		defer close(done)
		if previous != nil {
			select {
			case <-previous:
			case <-work.Done():
				return
			}
		}
		if work.Err() != nil {
			return
		}
		m.execute(work, *p)
	}()
}
func (m *ModelManager) execute(ctx context.Context, p management.Plan) {
	if p.Action == "stop" {
		m.update(p.Generation, "stopped", "", 0, 0, "")
		return
	}
	if !catalog.ValidModel(p.Model) || p.Model.ID != m.alias {
		m.update(p.Generation, "error", "invalid_model", 0, 0, "")
		return
	}
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		m.update(p.Generation, "error", "disk_full", 0, p.Model.Size, "")
		return
	}
	path := filepath.Join(m.dir, p.Model.SHA256+".gguf")
	downloadContext, cancelDownload := context.WithTimeout(ctx, 6*time.Hour)
	defer cancelDownload()
	verifiedExisting := false
	if m.ExistingModel != "" {
		info, e := os.Stat(m.ExistingModel)
		if e != nil || info.Size() != p.Model.Size {
			m.update(p.Generation, "error", "hash_mismatch", 0, p.Model.Size, "")
			return
		}
		m.update(p.Generation, "verifying", "", p.Model.Size, p.Model.Size, "")
		hash, e := fileHash(downloadContext, m.ExistingModel)
		if e != nil || hash != p.Model.SHA256 {
			m.update(p.Generation, "error", "hash_mismatch", 0, p.Model.Size, "")
			return
		}
		path = m.ExistingModel
		verifiedExisting = true
	}
	var downloadError error
	if !verifiedExisting {
		downloadError = m.download(downloadContext, p, path)
	}
	if err := downloadError; err != nil {
		if ctx.Err() == nil {
			code := "download_failed"
			if err.Error() == "hash_mismatch" || err.Error() == "disk_full" {
				code = err.Error()
			}
			m.update(p.Generation, "error", code, 0, p.Model.Size, "")
		}
		return
	}
	if p.Action == "download" {
		m.update(p.Generation, "downloaded", "", p.Model.Size, p.Model.Size, p.Model.SHA256)
		return
	}
	if p.Action != "start" {
		return
	}
	if m.binary == "" {
		m.update(p.Generation, "error", "engine_missing", 0, p.Model.Size, p.Model.SHA256)
		return
	}
	u, _ := url.Parse(m.engine)
	conn, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err == nil {
		conn.Close()
		m.update(p.Generation, "error", "external_engine_running", 0, 0, "")
		return
	}
	overrides := engine.Overrides{Slots: p.Slots, CtxPerSlot: p.CtxPerSlot, MaxSlots: m.capacity, ForceCPU: p.GPU == "cpu"}
	m.update(p.Generation, "starting", "", p.Model.Size, p.Model.Size, p.Model.SHA256)
	// The binary is a local operator setting, never supplied by the gateway or a model repository.
	for attempt := 0; attempt < 5 && ctx.Err() == nil; attempt++ {
		// The profile is chosen from the current hardware on every (re)start.
		runCtx, stopRun := context.WithCancel(ctx)
		m.mu.Lock()
		prof := engine.Auto(m.hw.Info(), p.Model.Size, overrides)
		m.run = &engineRun{profile: prof, overrides: overrides, modelBytes: p.Model.Size, auto: p.GPU != "cpu", cancel: stopRun}
		m.mu.Unlock()
		args := engine.Args(prof, path, m.alias, u.Hostname(), u.Port())
		cmd := exec.CommandContext(runCtx, m.binary, args...)
		cmd.Env = RuntimeEnvironment(m.binary)
		configureProcess(cmd)
		cmd.Cancel = func() error { return killProcessTree(cmd) }
		cmd.WaitDelay = 3 * time.Second
		if err = cmd.Start(); err == nil {
			// Actual readiness is checked by Runner.Ready, not this process-start event.
			m.update(p.Generation, "running", "", p.Model.Size, p.Model.Size, p.Model.SHA256)
			propsCtx, stopProps := context.WithCancel(ctx)
			go m.collectProps(propsCtx, p.Generation, p.GPU)
			err = cmd.Wait()
			stopProps()
		}
		stopRun()
		m.mu.Lock()
		restarted := m.run != nil && m.run.restart
		m.run = nil
		m.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if restarted {
			m.update(p.Generation, "starting", "", p.Model.Size, p.Model.Size, p.Model.SHA256)
			attempt = -1 // deliberate restart, not a crash: no backoff, reset the budget
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(1<<attempt) * time.Second):
		}
	}
	m.update(p.Generation, "error", "engine_failed", p.Model.Size, p.Model.Size, p.Model.SHA256)
}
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
func (m *ModelManager) download(ctx context.Context, p management.Plan, path string) error {
	spec := p.Model
	if info, err := os.Stat(path); err == nil && info.Size() == spec.Size {
		m.update(p.Generation, "verifying", "", spec.Size, spec.Size, "")
		h, e := fileHash(ctx, path)
		if e == nil && h == spec.SHA256 {
			return nil
		}
		if e == nil {
			_ = os.Remove(path)
		}
		return errors.New("hash_mismatch")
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
		return errors.New("disk_full")
	}
	if offset < spec.Size {
		req, _ := http.NewRequestWithContext(ctx, "GET", catalog.DownloadURL(spec), nil)
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		resp, err := m.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode == 200 {
			offset = 0
			if err = f.Truncate(0); err != nil {
				return err
			}
		} else if resp.StatusCode != 206 || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
			return errors.New("download_failed")
		}
		if _, err = f.Seek(offset, 0); err != nil {
			return err
		}
		m.update(p.Generation, "downloading", "", offset, spec.Size, "")
		buf := make([]byte, 1<<20)
		last := time.Time{}
		for {
			n, e := resp.Body.Read(buf)
			if offset+int64(n) > spec.Size {
				return errors.New("download_failed")
			}
			if n > 0 {
				written, we := f.Write(buf[:n])
				if we != nil {
					return errors.New("disk_full")
				}
				offset += int64(written)
			}
			if time.Since(last) > 250*time.Millisecond {
				m.update(p.Generation, "downloading", "", offset, spec.Size, "")
				last = time.Now()
			}
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
	if offset != spec.Size {
		return errors.New("download_failed")
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	m.update(p.Generation, "verifying", "", offset, spec.Size, "")
	hash, err := fileHash(ctx, part)
	if err != nil {
		return err
	}
	if hash != spec.SHA256 {
		os.Remove(part)
		return errors.New("hash_mismatch")
	}
	return os.Rename(part, path)
}
