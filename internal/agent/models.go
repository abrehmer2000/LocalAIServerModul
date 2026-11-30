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
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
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
	pending                    *Hardware // last differing observation awaiting confirmation
	pendingN                   int
	warnedNoGPU                bool
}

// engineRun describes the engine process currently owned by execute.
type engineRun struct {
	profiles   []engine.Profile // one per engine instance
	profile    engine.Profile   // profiles[0]
	alive      int              // instance processes currently started
	props      []instanceProps
	overrides  engine.Overrides
	modelBytes int64
	auto       bool // plan GPU mode is "auto": hardware changes may trigger a restart
	restart    bool // restart already requested for this process (at most once)
	cancel     context.CancelFunc
}

// instanceProps is the capacity one instance reported via /props.
type instanceProps struct {
	ok         bool
	slots, per int
	version    string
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

// redetect re-reads the hardware. A change is acted on only after two consecutive identical observations that
// differ from the current hardware (a single failed nvidia-smi under load must not read as "CPU"). While a GPU
// engine runs, "no GPU detected" is never treated as a change. A changed GPU/VRAM/RAM updates the report; if an
// engine started with GPU mode "auto" is running and the new automatic profile differs in backend or slots, the
// engine is restarted once with that profile. Identical hardware does nothing, so there is no restart loop.
func (m *ModelManager) redetect() {
	h := m.detect()
	m.mu.Lock()
	defer m.mu.Unlock()
	if reflect.DeepEqual(h, m.hw) {
		m.pending, m.pendingN = nil, 0
		return
	}
	if r := m.run; r != nil && r.profile.Backend != engine.BackendCPU && (h.Backend == engine.BackendCPU || len(h.GPUs) == 0) {
		m.pending, m.pendingN = nil, 0
		if !m.warnedNoGPU {
			m.warnedNoGPU = true
			slog.Warn("GPU detection found no GPU while a GPU engine is running; ignoring")
		}
		return
	}
	m.warnedNoGPU = false
	if m.pending != nil && reflect.DeepEqual(*m.pending, h) {
		m.pendingN++
	} else {
		m.pending, m.pendingN = &h, 1
	}
	if m.pendingN < 2 {
		return
	}
	m.pending, m.pendingN = nil, 0
	m.hw = h
	m.report.GPU, m.report.VRAMBytes, m.report.RAMBytes = h.GPU, h.VRAMBytes, h.RAMBytes
	if m.report.State != "running" {
		m.report.Backend = h.Backend
	}
	if r := m.run; r != nil && r.auto && !r.restart {
		np := engine.PlanInstances(h.Info(), r.modelBytes, r.overrides)
		if len(np) != len(r.profiles) || np[0].Backend != r.profile.Backend || np[0].Slots != r.profile.Slots {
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
		m.report.Instances, m.report.Constrained = 0, false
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
	overrides := engine.Overrides{Slots: p.Slots, CtxPerSlot: p.CtxPerSlot, MaxSlots: m.capacity, ForceCPU: p.GPU == "cpu"}
	m.update(p.Generation, "starting", "", p.Model.Size, p.Model.Size, p.Model.SHA256)
	for ctx.Err() == nil {
		// The profiles are chosen from the current hardware on every (re)start.
		m.mu.Lock()
		planned := len(engine.PlanInstances(m.hw.Info(), p.Model.Size, overrides))
		m.mu.Unlock()
		// Ports of the new plan are checked before every (re)start. Our own previous instances are already
		// stopped (they are free); a check that races with their socket teardown is retried once.
		if portInUse(m.engine, planned) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			if portInUse(m.engine, planned) {
				m.update(p.Generation, "error", "external_engine_running", 0, 0, "")
				return
			}
		}
		runCtx, stopRun := context.WithCancel(ctx)
		m.mu.Lock()
		profs := engine.PlanInstances(m.hw.Info(), p.Model.Size, overrides)
		run := &engineRun{profiles: profs, profile: profs[0], overrides: overrides, modelBytes: p.Model.Size, auto: p.GPU != "cpu", cancel: stopRun, props: make([]instanceProps, len(profs))}
		m.run = run
		if m.report.Generation == p.Generation {
			for _, pr := range profs {
				m.report.Constrained = m.report.Constrained || pr.Constrained
			}
		}
		m.mu.Unlock()
		var wg sync.WaitGroup
		for i := range profs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m.runInstance(runCtx, p, path, run, i)
			}()
		}
		wg.Wait()
		stopRun()
		m.mu.Lock()
		restarted := run.restart
		m.run = nil
		m.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if !restarted {
			break
		}
		// Deliberate restart (hardware change), not a crash: no backoff, fresh retry budget.
		m.update(p.Generation, "starting", "", p.Model.Size, p.Model.Size, p.Model.SHA256)
	}
	if ctx.Err() == nil {
		m.update(p.Generation, "error", "engine_failed", p.Model.Size, p.Model.Size, p.Model.SHA256)
	}
}

// portInUse reports whether any of the n instance ports (engine port + i) already has a
// listener, i.e. a foreign process would collide with an instance we are about to start.
func portInUse(engineURL string, n int) bool {
	base, err := url.Parse(engineURL)
	if err != nil {
		return false
	}
	for i := 0; i < max(n, 1); i++ {
		conn, err := net.DialTimeout("tcp", instanceURL(base, i).Host, time.Second)
		if err == nil {
			conn.Close()
			return true
		}
	}
	return false
}

// instanceURL returns the loopback URL of instance i: the configured engine port plus i.
func instanceURL(base *url.URL, i int) *url.URL {
	u := *base
	if port, err := strconv.Atoi(base.Port()); err == nil {
		u.Host = net.JoinHostPort(base.Hostname(), strconv.Itoa(port+i))
	}
	return &u
}

// runInstance supervises engine instance i with the existing retry/backoff (5 attempts, 1<<n seconds).
func (m *ModelManager) runInstance(runCtx context.Context, p management.Plan, path string, run *engineRun, i int) {
	base, _ := url.Parse(m.engine)
	u := instanceURL(base, i)
	prof := run.profiles[i]
	// The binary is a local operator setting, never supplied by the gateway or a model repository.
	for attempt := 0; attempt < 5 && runCtx.Err() == nil; attempt++ {
		args := engine.Args(prof, path, m.alias, u.Hostname(), u.Port())
		cmd := exec.CommandContext(runCtx, m.binary, args...)
		cmd.Env = RuntimeEnvironment(m.binary)
		configureProcess(cmd)
		cmd.Cancel = func() error { return killProcessTree(cmd) }
		cmd.WaitDelay = 3 * time.Second
		if err := cmd.Start(); err == nil {
			m.mu.Lock()
			run.alive++
			if m.report.Generation == p.Generation && m.report.State != "running" {
				m.mu.Unlock()
				// Actual readiness is checked by Runner.Ready, not this process-start event.
				m.update(p.Generation, "running", "", p.Model.Size, p.Model.Size, p.Model.SHA256)
				m.mu.Lock()
			}
			m.syncInstances(run, p.Generation)
			m.mu.Unlock()
			propsCtx, stopProps := context.WithCancel(runCtx)
			go m.collectInstanceProps(propsCtx, p.Generation, p.GPU, u.String(), run, i)
			_ = cmd.Wait()
			stopProps()
			m.mu.Lock()
			run.alive--
			run.props[i] = instanceProps{}
			m.syncInstances(run, p.Generation)
			m.aggregate(run, p.Generation, p.GPU)
			m.mu.Unlock()
		}
		if runCtx.Err() != nil {
			return
		}
		select {
		case <-runCtx.Done():
			return
		case <-time.After(time.Duration(1<<attempt) * time.Second):
		}
	}
}

// syncInstances publishes the running process count. Caller holds m.mu.
func (m *ModelManager) syncInstances(run *engineRun, gen string) {
	if m.report.Generation == gen && m.report.State == "running" {
		m.report.Instances = run.alive
	}
}

// aggregate sums slots and takes the minimum per-slot context over instances that reported props. Caller holds m.mu.
func (m *ModelManager) aggregate(run *engineRun, gen, planGPU string) {
	if m.report.Generation != gen || m.report.State != "running" {
		return
	}
	slots, per, ver := 0, 0, ""
	for _, ip := range run.props {
		if !ip.ok {
			continue
		}
		slots += ip.slots
		if per == 0 || ip.per < per {
			per = ip.per
		}
		if ver == "" {
			ver = ip.version
		}
	}
	m.report.Slots, m.report.CtxPerSlot, m.report.EngineVersion = slots, per, ver
	if slots == 0 {
		return
	}
	m.report.Backend = backendFor(planGPU, m.report.GPU)
	if m.report.Backend == engine.BackendCUDA && m.hw.Backend != "" && m.hw.Backend != engine.BackendCPU {
		m.report.Backend = m.hw.Backend
	}
}

// InstanceURLs lists the local URLs of the engine instances of the current run; the configured engine URL when none.
func (m *ModelManager) InstanceURLs() []*url.URL {
	base, _ := url.Parse(m.engine)
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 1
	if m.run != nil && len(m.run.profiles) > 1 {
		n = len(m.run.profiles)
	}
	out := make([]*url.URL, n)
	for i := range out {
		out[i] = instanceURL(base, i)
	}
	return out
}

// InstanceSlots lists the reported slot count per instance of the current run (0 = unknown), index-aligned with InstanceURLs.
func (m *ModelManager) InstanceSlots() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run == nil {
		return nil
	}
	out := make([]int, len(m.run.props))
	for i, p := range m.run.props {
		if p.ok {
			out[i] = p.slots
		}
	}
	return out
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
