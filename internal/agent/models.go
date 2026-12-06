package agent

import (
	"context"
	"localaiserver/internal/buildinfo"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/engine"
	"localaiserver/internal/fetch"
	"localaiserver/internal/management"
)

// ModelManager owns only its own process and files in its private model directory.
type ModelManager struct {
	keys                       keyring // per-start API keys of the owned engine instances
	scanners                   scannerSet
	ExistingModel              string
	store                      *modelStore                       // shared by the managers of dir
	local                      localFile                         // measurement of ExistingModel for the report
	openSource                 func(path string) (source, error) // opens the operator file (test seam)
	modelCheck                 func(path string) error           // GGUF validation of an operator-supplied file (test seam)
	mu                         sync.Mutex
	report                     management.Report
	cancel                     context.CancelFunc
	done                       chan struct{}
	dir, binary, engine, alias string
	reservedRAM, reservedVRAM  uint64         // memory left to other models on the same machine; subtracted from the plan
	onPlanned                  func(MemClaim) // set by the slot host to persist the claim
	ledger                     *MemoryLedger  // memory claims of the other slots of this agent (see slots.go); nil = single model
	slot                       int            // this manager's slot in ledger
	capacity                   int            // upper bound for automatically chosen slots when > 0; guarded by mu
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
	rt                         runtimeConfig
	rtBackend, rtVersion       string                     // of the automatically downloaded runtime in use
	demand                     *demand                    // the on-demand plan being served, nil otherwise (ondemand.go)
	evict                      func(context.Context) bool // unloads another on-demand slot to free memory; set by the slot host
	loadTimeout                time.Duration
	noHub                      bool // the operator switched off models of the open library
	idleTick, healthTick       time.Duration
	healthy                    func(context.Context, *url.URL) bool // health check of an engine instance (test seam)
}

// Option customises a ModelManager at construction (the single test-seam mechanism).
type Option func(*ModelManager)

// engineRun describes the engine process set currently owned by execute.
type engineRun struct {
	profiles   []engine.Profile // the plan: one per engine instance
	profile    engine.Profile
	alive      int // instance processes currently started
	props      []instanceProps
	layers     [][2]int // per instance: GPU layers and total layers from the engine log, {0, 0} = unknown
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

// stateUpdate is one report state change.
type stateUpdate struct {
	State      string
	Error      string
	Downloaded int64
	Total      int64
	SHA256     string
}

// WithoutHubModels makes the manager refuse plans for models of the open library (hub_models_disabled), so a compromised
// central cannot make this machine download and parse arbitrary GGUF files.
func WithoutHubModels(off bool) Option { return func(m *ModelManager) { m.noHub = off } }

// WithReservedRAM leaves bytes of RAM to another model on the same machine when sizing the engine.
func WithReservedRAM(bytes uint64) Option { return func(m *ModelManager) { m.reservedRAM = bytes } }

// WithReservedVRAM is WithReservedRAM for accelerator memory.
func WithReservedVRAM(bytes uint64) Option { return func(m *ModelManager) { m.reservedVRAM = bytes } }

// WithLedger makes the manager plan around what the other slots of the ledger hold, in addition to the fixed reserves.
func WithLedger(l *MemoryLedger, slot int) Option {
	return func(m *ModelManager) { m.ledger, m.slot = l, slot }
}

// WithOnPlanned is called with the memory claim each time the engine has been planned.
func WithOnPlanned(f func(MemClaim)) Option { return func(m *ModelManager) { m.onPlanned = f } }

// WithEvictor sets how an on-demand slot that finds no memory makes room: evict unloads one other unused on-demand
// slot and reports whether it did.
func WithEvictor(f func(context.Context) bool) Option { return func(m *ModelManager) { m.evict = f } }

// NewModelManager creates a manager that owns the engine processes and model files under dir.
func NewModelManager(dir, binary, engineURL, alias string, capacity int, opts ...Option) *ModelManager {
	m := &ModelManager{
		dir: dir, binary: binary, engine: engineURL, alias: alias, capacity: capacity,
		policy: defaultPolicy(), detect: detectHardware,
		loadTimeout: loadTimeoutFromEnv(), idleTick: defaultIdleTick, healthTick: defaultHealthTick,
	}
	m.client = newDownloadClient()
	for _, o := range opts {
		o(m)
	}
	hw := m.detect()
	m.hw = hw
	m.report = management.Report{
		AgentVersion: buildinfo.Version, SlotGrants: true, OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), GPU: hw.GPU,
		VRAMBytes: hw.VRAMBytes, RAMBytes: hw.RAMBytes, Backend: hw.Backend, State: management.StateIdle,
	}
	m.report.NoHubModels = m.noHub
	m.store = storeFor(dir)
	m.store.register(m)
	m.startWatch()
	return m
}

// newDownloadClient follows redirects only to downloadHosts.
func newDownloadClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &http.Client{Transport: transport, CheckRedirect: fetch.RedirectPolicy("", downloadHosts)}
}

// Report returns a snapshot of the current report.
func (m *ModelManager) Report() management.Report {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.report
	if d := m.demand; d != nil && r.State == management.StateRunning {
		r.UnloadAt = d.unloadAt().Unix()
	}
	m.local.overlay(m.ExistingModel, &r)
	if m.ledger != nil && m.slot == 0 {
		l := m.ledger.Report(m.hw.Info())
		r.Ledger = &l
	}
	return r
}

// Close cancels the running plan, waits for its engine processes and stops hardware re-detection.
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
	m.local.stop()
	m.store.unregister(m)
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
	switch u.State {
	case management.StateError, management.StateStopped, management.StateDownloaded, management.StateIdle, management.StateStandby:
		if m.ledger != nil {
			m.ledger.Release(m.slot) // a slot that does not run holds no memory
		}
	}
	m.report.Downloaded = u.Downloaded
	m.report.Total = u.Total
	m.report.SHA256 = u.SHA256
	if u.State != management.StateRunning {
		// The measured engine profile is only valid while that engine process runs.
		m.report.Slots, m.report.CtxPerSlot, m.report.Backend, m.report.EngineVersion = 0, 0, "", ""
		m.report.Instances, m.report.Constrained, m.report.Vision = 0, false, false
		m.report.GPULayers, m.report.TotalLayers = 0, 0
	}
}

// SetCapacityLimit changes the slot bound used at the next engine (re)start; n <= 0 is ignored.
func (m *ModelManager) SetCapacityLimit(n int) {
	if n <= 0 {
		return
	}
	m.mu.Lock()
	m.capacity = n
	m.mu.Unlock()
}

// capacityLimit returns the current slot bound; 0 means unbounded.
func (m *ModelManager) capacityLimit() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.capacity
}

// Apply starts executing plan p unless its generation is already current; a previous plan is cancelled first.
func (m *ModelManager) Apply(ctx context.Context, p *management.Plan) {
	if p == nil {
		m.store.noteIdle(m) // nothing planned: this slot must not hold back the model cleanup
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
	m.report.VisionNote = ""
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

// execute reconciles the plan generation against local state: prepareModel, then startEngine for "start".
func (m *ModelManager) execute(ctx context.Context, p management.Plan) {
	used := false
	defer func() {
		if !used {
			m.store.noteIdle(m)
		}
	}()
	if p.Action == "stop" {
		m.update(p.Generation, stateUpdate{State: management.StateStopped})
		return
	}
	if p.Model.Hub && m.noHub {
		m.update(p.Generation, stateUpdate{State: management.StateError, Error: management.ErrHubModelsDisabled})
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
		// A pre-download must not push the running model out of the keep list; its fresh files are not cleaned up for a day.
		m.update(p.Generation, modelUpdate(p, management.StateDownloaded))
	case "start":
		used = true
		m.store.noteUsed(m, p.Model.SHA256)
		switch {
		case !m.ensureRuntime(ctx, p):
		case p.OnDemand:
			m.serveOnDemand(ctx, p, path)
		default:
			m.startEngine(ctx, p, path)
		}
	}
}

// prepareModel makes the verified model file available (private copy of the operator file, or download) and returns its path.
func (m *ModelManager) prepareModel(ctx context.Context, p management.Plan) (string, bool) {
	m.store.cleanup()
	defer m.store.setInflight(m, 0)
	m.store.beginPreparing(p.Model.SHA256)
	defer m.store.endPreparing(p.Model.SHA256)
	path := filepath.Join(m.dir, p.Model.SHA256+".gguf")
	if m.ExistingModel == "" && catalog.IsLocalCommit(p.Model.Commit) {
		m.fail(p, management.ErrModelNotDownloaded, 0, "")
		return "", false
	}
	if m.ExistingModel != "" {
		// No deadline: a copy that hangs ends by its stall detection, and a deadline would end it unreported.
		if !m.copyLocal(ctx, p, path) {
			return "", false
		}
		return path, true
	}
	downloadContext, cancelDownload := context.WithTimeout(ctx, 6*time.Hour)
	defer cancelDownload()
	if err := m.downloadWithRetry(downloadContext, p, path); err != nil {
		if ctx.Err() == nil {
			m.fail(p, downloadCode(err), 0, "")
		}
		return "", false
	}
	m.fetchProjector(downloadContext, p, path)
	return path, true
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
