package agent

import (
	"context"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

// startEngine plans, launches and supervises the engine instances until cancelled or given up.
func (m *ModelManager) startEngine(ctx context.Context, p management.Plan, path string) {
	if m.binary == "" {
		m.fail(p, management.ErrEngineMissing, p.Model.Size, p.Model.SHA256)
		return
	}
	overrides := engine.Overrides{
		Slots: p.Slots, CtxPerSlot: p.CtxPerSlot, MaxSlots: m.capacityLimit(), ForceCPU: p.GPU == "cpu", Model: loadModelMeta(path),
	}
	if p.Model.Embedding {
		overrides = embeddingOverrides(overrides)
	}
	m.updateStarting(p)
	if m.ledger != nil {
		defer m.ledger.Release(m.slot) // an idle slot holds no planned memory
	}
	code := ""
	for ctx.Err() == nil {
		run, runCtx, ok := m.beginRunWaiting(ctx, p, path, overrides)
		if !ok {
			return
		}
		var wg sync.WaitGroup
		for i := range run.profiles {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m.runInstance(runCtx, p, path, run, i)
			}()
		}
		wg.Wait()
		run.cancel()
		var restarted bool
		restarted, code = m.endRun(run)
		if ctx.Err() != nil {
			return
		}
		if !restarted {
			break
		}
		// Deliberate restart (hardware change), not a crash: no backoff, fresh retry budget.
		m.updateStarting(p)
		// New hardware may need another runtime build (a GPU build instead of the CPU one).
		if !m.ensureRuntime(ctx, p) {
			return
		}
		overrides.MaxSlots = m.capacityLimit()
	}
	if ctx.Err() == nil {
		m.failEngine(p, code)
	}
}

// modelUpdate is the update for a plan whose model file is complete and verified.
func modelUpdate(p management.Plan, state string) stateUpdate {
	return stateUpdate{State: state, Downloaded: p.Model.Size, Total: p.Model.Size, SHA256: p.Model.SHA256}
}

func (m *ModelManager) updateStarting(p management.Plan) {
	m.update(p.Generation, modelUpdate(p, management.StateStarting))
}

// failEngine reports that every instance gave up; a missing diagnosis becomes the generic engine_failed.
func (m *ModelManager) failEngine(p management.Plan, code string) {
	if code == "" {
		code = management.ErrEngineFailed
	}
	slog.Error("engine stopped, all instances failed", "code", code)
	u := modelUpdate(p, management.StateError)
	u.Error = code
	m.update(p.Generation, u)
}

// planInstances plans the instances and claims their memory. Other slots plan concurrently: reading what they hold
// and claiming ours is one step in the ledger, and the main model plans before the others so it gets the memory
// it was sized for. fit is false when the instances do not fit next to the other models.
func (m *ModelManager) planInstances(
	ctx context.Context, p management.Plan, overrides engine.Overrides,
) (profs []engine.Profile, claim MemClaim, fit bool) {
	if m.ledger != nil {
		m.ledger.waitForMain(ctx, m.slot)
	}
	m.mu.Lock()
	hw := m.hw.Info()
	m.mu.Unlock()
	for {
		fit = m.tryPlanMemory(func(others MemClaim) (MemClaim, bool) {
			info := withoutMemory(hw, others)
			profs = engine.PlanInstances(info, p.Model.Size, overrides)
			var ok bool
			claim, ok = footprintNextTo(profs, p.Model.Size, overrides.Model, info, hw, others)
			return claim, ok
		})
		// An on-demand model pushes out the least recently used unused one, as long as there is one.
		if fit || !p.OnDemand || m.evict == nil || ctx.Err() != nil || !m.evict(ctx) {
			return profs, claim, fit
		}
	}
}

// Pauses between two planning attempts of a slot that found no memory; memory given back wakes it earlier.
const (
	memoryRetryMin = 5 * time.Second
	memoryRetryMax = time.Minute
)

// beginRunWaiting is beginRun, but a slot that does not fit next to the other models keeps its error visible and
// plans again whenever another slot gave memory back, so nobody has to restart it.
func (m *ModelManager) beginRunWaiting(
	ctx context.Context, p management.Plan, path string, overrides engine.Overrides,
) (*engineRun, context.Context, bool) {
	wait, retried := memoryRetryMin, false
	for {
		run, runCtx, ok := m.beginRun(ctx, p, path, overrides)
		if ok && retried {
			m.updateStarting(p) // the memory error is over
		}
		if ok || m.ledger == nil || !m.shortOfMemory(p.Generation) || !m.ledger.waitChange(ctx, wait) {
			return run, runCtx, ok
		}
		wait, retried = min(2*wait, memoryRetryMax), true
	}
}

// shortOfMemory reports whether the last planning of generation gen failed for lack of memory.
func (m *ModelManager) shortOfMemory(gen string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.report.Generation == gen && m.report.Error == management.ErrInsufficientMemorySlot
}

// beginRun plans the instances from the current hardware, checks their ports and publishes the run.
// It returns false when the run must not start (cancelled or a foreign engine owns a port).
func (m *ModelManager) beginRun(
	ctx context.Context, p management.Plan, path string, overrides engine.Overrides,
) (*engineRun, context.Context, bool) {
	profs, claim, fit := m.planInstances(ctx, p, overrides)
	if !fit {
		if ctx.Err() == nil {
			m.update(p.Generation, stateUpdate{State: management.StateError, Error: management.ErrInsufficientMemorySlot})
		}
		return nil, nil, false
	}
	if m.onPlanned != nil {
		m.onPlanned(claim)
	}
	// The claim is held from here on; every early return below must give it back.
	release := func() {
		if m.ledger != nil {
			m.ledger.Release(m.slot)
		}
	}
	for i := range profs {
		profs[i].Embedding = p.Model.Embedding
		if p.Model.Embedding {
			profs[i].Threads = min(profs[i].Threads, embeddingThreads)
		} else {
			profs[i].MMProj = findMMProj(path)
		}
	}
	// Our own previous instances are already stopped; a check racing with their socket teardown is retried once.
	if portInUse(m.engine, len(profs)) {
		select {
		case <-ctx.Done():
			release()
			return nil, nil, false
		case <-time.After(time.Second):
		}
		if portInUse(m.engine, len(profs)) {
			release()
			m.update(p.Generation, stateUpdate{State: management.StateError, Error: management.ErrExternalEngineRunning})
			return nil, nil, false
		}
	}
	runCtx, stopRun := context.WithCancel(ctx)
	run := &engineRun{
		profiles: profs, profile: profs[0], overrides: overrides, modelBytes: p.Model.Size, auto: p.GPU != "cpu",
		cancel: stopRun, props: make([]instanceProps, len(profs)), layers: make([][2]int, len(profs)), codes: make([]string, len(profs)),
	}
	m.mu.Lock()
	m.run = run
	if m.report.Generation == p.Generation {
		for _, pr := range profs {
			m.report.Constrained = m.report.Constrained || pr.Constrained
			m.report.Vision = pr.MMProj != ""
		}
	}
	m.mu.Unlock()
	slog.Info("engine starting", "instances", len(profs), "backend", profs[0].Backend, "slots", profs[0].Slots,
		"ctx_per_slot", profs[0].CtxPerSlot, "kv_type", profs[0].KVCacheType, "constrained", profs[0].Constrained)
	return run, runCtx, true
}

// endRun unpublishes the run and returns whether a restart was requested plus the best failure code.
func (m *ModelManager) endRun(run *engineRun) (restarted bool, code string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.run = nil
	return run.restart, pickCode(run.codes)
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

// Limits of an embedding engine. It often shares the machine with a chat engine, so it stays small:
// CPU only (the GPU belongs to the chat model), few threads, and a context that fits typical RAG chunks.
const (
	embeddingSlots      = 2
	embeddingCtxPerSlot = 8192
	embeddingThreads    = 2
	// SlotPortStep separates the engine ports of the slots of one agent (slot k uses port + 16k + GPU index).
	SlotPortStep = 16
)

// embeddingOverrides applies the embedding limits unless the operator's plan set slots or context itself.
func embeddingOverrides(o engine.Overrides) engine.Overrides {
	o.ForceCPU = true
	if o.Slots == 0 {
		o.Slots = embeddingSlots
		if o.MaxSlots > 0 {
			o.Slots = min(o.Slots, o.MaxSlots)
		}
	}
	if o.CtxPerSlot == 0 {
		o.CtxPerSlot = embeddingCtxPerSlot
		// A context beyond what the model was trained for only wastes memory.
		if o.Model != nil && o.Model.TrainCtx > 0 {
			o.CtxPerSlot = min(o.CtxPerSlot, o.Model.TrainCtx)
		}
	}
	return o
}

// OffsetEngineURL returns the loopback engine URL whose port is n above that of raw.
func OffsetEngineURL(raw string, n int) (string, error) {
	base, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	return instanceURL(base, n).String(), nil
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
	prof := run.profiles[i]
	if prof.Embedding {
		prof.Pooling = embeddingPooling(path)
	}
	s := supervisor{
		binary: m.binary,
		keys:   &m.keys, hostport: u.Host, scanners: &m.scanners,
		args:   engine.Args(prof, path, m.alias, u.Hostname(), u.Port()),
		policy: m.policy,
		log:    slog.With("instance", i),
		onOffload: func(gpu, total int) {
			m.mu.Lock()
			run.layers[i] = [2]int{gpu, total}
			m.aggregate(run, p.Generation, p.GPU)
			m.mu.Unlock()
		},
		onStart: func() {
			m.mu.Lock()
			run.alive++
			if m.report.Generation == p.Generation && m.report.State != management.StateRunning {
				m.mu.Unlock()
				// Actual readiness is checked by Runner.Ready, not this process-start event.
				m.update(p.Generation, modelUpdate(p, management.StateRunning))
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
			run.props[i], run.layers[i] = instanceProps{}, [2]int{}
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
	// Per-instance values are not summed; the instance with the fewest GPU layers is the one worth showing.
	m.report.GPULayers, m.report.TotalLayers = 0, 0
	for _, l := range run.layers {
		if planGPU != "cpu" && l[1] > 0 && (m.report.TotalLayers == 0 || l[0] < m.report.GPULayers) {
			m.report.GPULayers, m.report.TotalLayers = l[0], l[1]
		}
	}
	if slots == 0 {
		return
	}
	m.report.Backend = backendFor(planGPU, m.report.GPU)
	if m.report.Backend == engine.BackendCUDA && m.hw.Backend != "" && m.hw.Backend != engine.BackendCPU {
		m.report.Backend = m.hw.Backend
	}
	// On Linux an NVIDIA GPU runs the Vulkan build; report what actually runs, not what was detected.
	if m.report.Backend != engine.BackendCPU && m.rtBackend != "" && m.rtBackend != engine.BackendCPU {
		m.report.Backend = m.rtBackend
	}
}
