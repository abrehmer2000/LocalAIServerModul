package agent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

// ModelManager owns only its own process and files in its private model directory.
type ModelManager struct {
	keys                       keyring // per-start API keys of the owned engine instances
	ExistingModel              string
	mu                         sync.Mutex
	report                     management.Report
	cancel                     context.CancelFunc
	done                       chan struct{}
	dir, binary, engine, alias string
	capacity                   int // upper bound for automatically chosen slots when > 0
	client                     *http.Client
	policy                     policy
	hw                         Hardware
	detect                     func() Hardware
	run                        *engineRun
	stopWatch                  context.CancelFunc
	watchDone                  chan struct{}
	pending                    *Hardware // last differing observation awaiting confirmation
	pendingN                   int
	warnedNoGPU                bool
}

// Option customises a ModelManager at construction (the single test-seam mechanism).
type Option func(*ModelManager)

// engineRun describes the engine process set currently owned by execute.
type engineRun struct {
	profiles   []engine.Profile // the plan: one per engine instance
	profile    engine.Profile   // profiles[0]
	alive      int              // instance processes currently started
	props      []instanceProps
	codes      []string // per instance: error code it was given up with ("" = still supervised or cancelled)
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

// stateUpdate is one report state change; it replaces the former positional arguments.
type stateUpdate struct {
	State      string
	Error      string
	Downloaded int64
	Total      int64
	SHA256     string
}

func NewModelManager(dir, binary, engineURL, alias string, capacity int, opts ...Option) *ModelManager {
	m := &ModelManager{dir: dir, binary: binary, engine: engineURL, alias: alias, capacity: capacity, policy: defaultPolicy(), detect: detectHardware}
	m.client = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		host := req.URL.Hostname()
		if len(via) > 8 || req.URL.Scheme != "https" || !(host == "huggingface.co" || strings.HasSuffix(host, ".huggingface.co") || strings.HasSuffix(host, ".hf.co")) {
			return errors.New("download_redirect_rejected")
		}
		return nil
	}}
	for _, o := range opts {
		o(m)
	}
	hw := m.detect()
	m.hw = hw
	m.report = management.Report{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), GPU: hw.GPU, VRAMBytes: hw.VRAMBytes, RAMBytes: hw.RAMBytes, Backend: hw.Backend, State: management.StateIdle}
	m.startWatch()
	return m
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
func (m *ModelManager) update(gen string, u stateUpdate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.report.Generation != gen {
		return
	}
	m.report.State = u.State
	m.report.Error = u.Error
	m.report.Downloaded = u.Downloaded
	m.report.Total = u.Total
	m.report.SHA256 = u.SHA256
	if u.State != management.StateRunning {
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

// fail reports a terminal error state for the plan.
func (m *ModelManager) fail(p management.Plan, code string, downloaded int64, hash string) {
	m.update(p.Generation, stateUpdate{State: management.StateError, Error: code, Downloaded: downloaded, Total: p.Model.Size, SHA256: hash})
}

func (m *ModelManager) execute(ctx context.Context, p management.Plan) {
	if p.Action == "stop" {
		m.update(p.Generation, stateUpdate{State: management.StateStopped})
		return
	}
	if !catalog.ValidModel(p.Model) || p.Model.ID != m.alias {
		m.update(p.Generation, stateUpdate{State: management.StateError, Error: management.ErrInvalidModel})
		return
	}
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		m.fail(p, management.ErrDiskFull, 0, "")
		return
	}
	path, ok := m.prepareModel(ctx, p)
	if !ok {
		return
	}
	switch p.Action {
	case "download":
		m.update(p.Generation, stateUpdate{State: management.StateDownloaded, Downloaded: p.Model.Size, Total: p.Model.Size, SHA256: p.Model.SHA256})
	case "start":
		m.startEngine(ctx, p, path)
	}
}

// prepareModel makes the verified model file available (existing operator file or download) and returns its path.
func (m *ModelManager) prepareModel(ctx context.Context, p management.Plan) (string, bool) {
	path := filepath.Join(m.dir, p.Model.SHA256+".gguf")
	downloadContext, cancelDownload := context.WithTimeout(ctx, 6*time.Hour)
	defer cancelDownload()
	if m.ExistingModel != "" {
		info, e := os.Stat(m.ExistingModel)
		if e != nil || info.Size() != p.Model.Size {
			m.fail(p, management.ErrHashMismatch, 0, "")
			return "", false
		}
		m.update(p.Generation, stateUpdate{State: management.StateVerifying, Downloaded: p.Model.Size, Total: p.Model.Size})
		hash, e := fileHash(downloadContext, m.ExistingModel)
		if e != nil || hash != p.Model.SHA256 {
			m.fail(p, management.ErrHashMismatch, 0, "")
			return "", false
		}
		return m.ExistingModel, true
	}
	if err := m.downloadWithRetry(downloadContext, p, path); err != nil {
		if ctx.Err() == nil {
			m.fail(p, downloadCode(err), 0, "")
		}
		return "", false
	}
	return path, true
}

// startEngine plans, launches and supervises the engine instances until cancelled or given up.
func (m *ModelManager) startEngine(ctx context.Context, p management.Plan, path string) {
	if m.binary == "" {
		m.fail(p, management.ErrEngineMissing, p.Model.Size, p.Model.SHA256)
		return
	}
	overrides := engine.Overrides{Slots: p.Slots, CtxPerSlot: p.CtxPerSlot, MaxSlots: m.capacity, ForceCPU: p.GPU == "cpu", Model: loadModelMeta(path)}
	m.update(p.Generation, stateUpdate{State: management.StateStarting, Downloaded: p.Model.Size, Total: p.Model.Size, SHA256: p.Model.SHA256})
	code := ""
	for ctx.Err() == nil {
		// The plan is made once per start, from the current hardware, and used for the port check and the launch.
		m.mu.Lock()
		profs := engine.PlanInstances(m.hw.Info(), p.Model.Size, overrides)
		m.mu.Unlock()
		// Ports of the new plan are checked before every (re)start. Our own previous instances are already
		// stopped (they are free); a check that races with their socket teardown is retried once.
		if portInUse(m.engine, len(profs)) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			if portInUse(m.engine, len(profs)) {
				m.update(p.Generation, stateUpdate{State: management.StateError, Error: management.ErrExternalEngineRunning})
				return
			}
		}
		runCtx, stopRun := context.WithCancel(ctx)
		run := &engineRun{profiles: profs, profile: profs[0], overrides: overrides, modelBytes: p.Model.Size, auto: p.GPU != "cpu", cancel: stopRun,
			props: make([]instanceProps, len(profs)), codes: make([]string, len(profs))}
		m.mu.Lock()
		m.run = run
		if m.report.Generation == p.Generation {
			for _, pr := range profs {
				m.report.Constrained = m.report.Constrained || pr.Constrained
			}
		}
		m.mu.Unlock()
		slog.Info("engine starting", "instances", len(profs), "backend", profs[0].Backend, "slots", profs[0].Slots,
			"ctx_per_slot", profs[0].CtxPerSlot, "kv_type", profs[0].KVCacheType, "constrained", profs[0].Constrained)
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
		code = pickCode(run.codes)
		m.run = nil
		m.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if !restarted {
			break
		}
		// Deliberate restart (hardware change), not a crash: no backoff, fresh retry budget.
		m.update(p.Generation, stateUpdate{State: management.StateStarting, Downloaded: p.Model.Size, Total: p.Model.Size, SHA256: p.Model.SHA256})
	}
	if ctx.Err() == nil {
		if code == "" {
			code = management.ErrEngineFailed
		}
		slog.Error("engine stopped, all instances failed", "code", code)
		m.update(p.Generation, stateUpdate{State: management.StateError, Error: code, Downloaded: p.Model.Size, Total: p.Model.Size, SHA256: p.Model.SHA256})
	}
}

// pickCode returns the most informative failure code: a specific diagnosis beats the generic engine_failed.
func pickCode(codes []string) string {
	best := ""
	for _, c := range codes {
		if c != "" && (best == "" || best == management.ErrEngineFailed) {
			best = c
		}
	}
	return best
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

// runInstance supervises engine instance i. When it gives up (crash budget exhausted or a deterministic
// failure) the other instances keep running and the report's Instances shrinks accordingly.
func (m *ModelManager) runInstance(runCtx context.Context, p management.Plan, path string, run *engineRun, i int) {
	base, _ := url.Parse(m.engine)
	u := instanceURL(base, i)
	var stopProps context.CancelFunc
	s := supervisor{
		binary: m.binary,
		keys:   &m.keys, hostport: u.Host,
		args:   engine.Args(run.profiles[i], path, m.alias, u.Hostname(), u.Port()),
		policy: m.policy,
		log:    slog.With("instance", i),
		onStart: func() {
			m.mu.Lock()
			run.alive++
			if m.report.Generation == p.Generation && m.report.State != management.StateRunning {
				m.mu.Unlock()
				// Actual readiness is checked by Runner.Ready, not this process-start event.
				m.update(p.Generation, stateUpdate{State: management.StateRunning, Downloaded: p.Model.Size, Total: p.Model.Size, SHA256: p.Model.SHA256})
				m.mu.Lock()
			}
			m.syncInstances(run, p.Generation)
			m.mu.Unlock()
			var propsCtx context.Context
			propsCtx, stopProps = context.WithCancel(runCtx)
			go m.collectInstanceProps(propsCtx, p.Generation, p.GPU, u.String(), run, i)
		},
		onExit: func() {
			if stopProps != nil {
				stopProps()
			}
			m.mu.Lock()
			run.alive--
			run.props[i] = instanceProps{}
			m.syncInstances(run, p.Generation)
			m.aggregate(run, p.Generation, p.GPU)
			m.mu.Unlock()
		},
	}
	code := s.run(runCtx)
	if code == "" {
		return
	}
	m.mu.Lock()
	run.codes[i] = code
	remaining := run.alive
	m.mu.Unlock()
	if remaining > 0 {
		slog.Warn("engine instance given up, continuing with the remaining instances", "instance", i, "code", code, "remaining", remaining)
	}
}

// syncInstances publishes the running process count. Caller holds m.mu.
func (m *ModelManager) syncInstances(run *engineRun, gen string) {
	if m.report.Generation == gen && m.report.State == management.StateRunning {
		m.report.Instances = run.alive
	}
}

// aggregate sums slots and takes the minimum per-slot context over instances that reported props. Caller holds m.mu.
func (m *ModelManager) aggregate(run *engineRun, gen, planGPU string) {
	if m.report.Generation != gen || m.report.State != management.StateRunning {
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
