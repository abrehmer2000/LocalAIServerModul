package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

// MaxSlots is how many models one agent can serve. Every slot is a complete node of its own (own identity, own
// engine process, own state), so the control plane still sees "one node = one model". Slot 0 is the main model;
// slot 1 is the embedding companion. The slots share the machine's memory through a MemoryLedger.
const MaxSlots = management.MaxModelSlots

// SlotStatePath is the identity file of slot k below the agent directory. Slot 0 keeps the original agent.json.
// Slot 1 keeps the directory the embedding companion always used, so existing installs need no migration.
func SlotStatePath(dir string, k int) string {
	switch k {
	case 0:
		return filepath.Join(dir, "agent.json")
	case 1:
		return filepath.Join(dir, "embedding", "agent.json")
	}
	return filepath.Join(dir, "slots", fmt.Sprint(k), "agent.json")
}

// SlotEngineURL is the loopback engine URL of slot k: the base port plus SlotPortStep per slot.
func SlotEngineURL(base string, k int) (string, error) {
	if k < 0 || k >= MaxSlots {
		return "", errors.New("invalid_slot")
	}
	return OffsetEngineURL(base, k*SlotPortStep)
}

// MemClaim is memory held (or expected to be held) by one model: weights, projector and KV cache.
type MemClaim struct{ RAM, VRAM uint64 }

// MemoryLedger records what each slot of the agent occupies so that no start plans memory another slot already holds.
// Until a slot has planned its engine it counts with its estimate (e.g. the embedding model's fixed reserve).
type MemoryLedger struct {
	mu    sync.Mutex
	slots map[int]*ledgerEntry
}

type ledgerEntry struct {
	estimate, planned MemClaim
	hasPlanned        bool
	everPlanned       bool // the slot has planned at least once since it was registered
}

// entry returns slot k's entry, creating it; l.mu must be held.
func (l *MemoryLedger) entry(k int) *ledgerEntry {
	if l.slots == nil {
		l.slots = map[int]*ledgerEntry{}
	}
	if l.slots[k] == nil {
		l.slots[k] = &ledgerEntry{}
	}
	return l.slots[k]
}

// Register declares slot k with a placeholder claim, used until the slot's engine has been planned.
func (l *MemoryLedger) Register(k int, estimate MemClaim) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entry(k).estimate = estimate
}

// Plan replaces the slot's claim by the real footprint of its planned engine.
func (l *MemoryLedger) Plan(k int, c MemClaim) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(k)
	e.planned, e.hasPlanned = c, true
}

// TryPlan lets slot k claim memory: plan gets what the other slots hold and returns the slot's claim, and false
// when it does not fit. Reading the others and recording the claim happen under one lock, so two slots that plan
// at the same time can never both take the same memory.
func (l *MemoryLedger) TryPlan(k int, reserved MemClaim, plan func(others MemClaim) (MemClaim, bool)) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	others := reserved
	for i, e := range l.slots {
		if i != k {
			c := e.claim()
			others.RAM += c.RAM
			others.VRAM += c.VRAM
		}
	}
	claim, ok := plan(others)
	if ok {
		e := l.entry(k)
		e.planned, e.hasPlanned, e.everPlanned = claim, true, true
	}
	return ok
}

// planPriority is how long slot k > 0 waits for slot 0 to plan first: the main model gets its memory before
// the others take theirs.
var planPriority = 2 * time.Minute

// waitForMain blocks a slot other than 0 until slot 0 has planned, it is gone, or planPriority has passed.
func (l *MemoryLedger) waitForMain(ctx context.Context, k int) {
	if k == 0 {
		return
	}
	deadline := time.Now().Add(planPriority)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		e := l.slots[0]
		done := e == nil || e.everPlanned
		l.mu.Unlock()
		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (e *ledgerEntry) claim() MemClaim {
	if e.hasPlanned {
		return e.planned
	}
	return e.estimate
}

// Release drops the planned claim (engine stopped); the slot falls back to its estimate.
func (l *MemoryLedger) Release(k int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.slots[k]; e != nil {
		e.hasPlanned = false
	}
}

// Remove forgets slot k entirely.
func (l *MemoryLedger) Remove(k int) {
	l.mu.Lock()
	delete(l.slots, k)
	l.mu.Unlock()
}

// Report is the split of the machine's memory between the slots; hw is what the machine has in total.
func (l *MemoryLedger) Report(hw engine.HardwareInfo) management.Ledger {
	all := l.Others(-1)
	return management.Ledger{
		RAMUsed: all.RAM, RAMFree: saturatingSub(hw.RAMBytes, all.RAM),
		VRAMUsed: all.VRAM, VRAMFree: saturatingSub(hw.VRAMBytes, all.VRAM),
	}
}

// Others is the sum of the claims of all slots except k.
func (l *MemoryLedger) Others(k int) MemClaim {
	l.mu.Lock()
	defer l.mu.Unlock()
	var sum MemClaim
	for i, e := range l.slots {
		if i == k {
			continue
		}
		c := e.claim()
		sum.RAM += c.RAM
		sum.VRAM += c.VRAM
	}
	return sum
}

// tryPlanMemory runs plan with the memory the other models hold and records the returned claim for this slot
// when plan accepts it. Without a ledger (single model) only the fixed reservation counts.
func (m *ModelManager) tryPlanMemory(plan func(others MemClaim) (MemClaim, bool)) bool {
	reserved := MemClaim{RAM: m.reservedRAM, VRAM: m.reservedVRAM}
	if m.ledger == nil {
		_, ok := plan(reserved)
		return ok
	}
	return m.ledger.TryPlan(m.slot, reserved, plan)
}

// withoutMemory returns the hardware as the planner may use it after the other models took their share.
// A claim does not say on which GPU it sits, so its VRAM is taken evenly from all GPUs (the total stays exact).
func withoutMemory(info engine.HardwareInfo, taken MemClaim) engine.HardwareInfo {
	info.RAMBytes = saturatingSub(info.RAMBytes, taken.RAM)
	if taken.VRAM > 0 && info.VRAMBytes > 0 {
		info.VRAMBytes = saturatingSub(info.VRAMBytes, taken.VRAM)
		per := make([]uint64, len(info.GPUVRAM))
		for i, v := range info.GPUVRAM {
			per[i] = saturatingSub(v, taken.VRAM/uint64(len(info.GPUVRAM)))
		}
		info.GPUVRAM = per
	}
	return info
}

func saturatingSub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

// guessedKVBytesPerToken is a deliberately generous KV size (larger than a 7-13B model at f16) for models whose
// metadata does not tell it. It is what the ledger holds for such a slot: counting 0 would let another slot take
// memory this one needs.
const guessedKVBytesPerToken = 256 << 10

// planFootprint estimates the memory the planned instances occupy: weights plus KV cache per instance. What does
// not fit the accelerator spills to RAM, as llama.cpp does. unknownKV is counted per token when the model's KV size
// is unknown.
func planFootprint(profs []engine.Profile, modelBytes int64, meta *engine.ModelMeta, info engine.HardwareInfo, unknownKV int64) MemClaim {
	var total, gpu uint64
	for _, p := range profs {
		model := modelBytes
		if meta != nil {
			model += meta.ProjBytes
		}
		kv := meta.KVBytesPerToken(p.KVCacheType)
		if kv <= 0 {
			kv = unknownKV
		}
		n := uint64(model + int64(p.Slots)*int64(p.CtxPerSlot)*kv)
		total += n
		if p.GPU != "cpu" && p.Backend != "" && p.Backend != engine.BackendCPU {
			gpu += n
		}
	}
	gpu = min(gpu, info.VRAMBytes)
	return MemClaim{RAM: total - gpu, VRAM: gpu}
}

// SlotSpec describes one slot to start.
type SlotSpec struct {
	Index         int
	ExistingModel string   // operator's GGUF; "" = the model comes from the catalog
	Estimate      MemClaim // memory to keep free for this slot until its engine has been planned
}

// Slot is one running node of the agent.
type Slot struct {
	Index  int
	Runner *Runner
	cancel context.CancelFunc
	done   chan struct{}
}

// SlotHost runs the slots of one agent. The paths and the engine port derive from the agent directory and the
// base engine URL, so slot 0 is exactly the single-model agent of earlier versions.
type SlotHost struct {
	Ledger *MemoryLedger
	dir    string
	engine string
	binary string
	models string
	mu     sync.Mutex
	slots  map[int]*Slot
	ctx    context.Context // lives as long as the agent; slots granted later run under it
	closed bool

	syncMu      sync.Mutex // guards the grant queue below (see queueSync)
	syncQueue   []syncItem
	syncPending map[string]bool
	acks        map[string]management.SlotAck // outcomes not yet confirmed by a heartbeat answer
	revoked     map[string]bool               // revoked slot devices: queued (false) or dropped, not yet confirmed (true)
	syncing     bool
	add         func(context.Context, *Runner, management.SlotGrant) error // addSlot; a seam for tests
}

// NewSlotHost creates a host for the agent directory dir with the base engine URL, engine binary and model directory.
func NewSlotHost(dir, engineURL, binary, models string) *SlotHost {
	h := &SlotHost{Ledger: &MemoryLedger{}, dir: dir, engine: engineURL, binary: binary, models: models,
		slots: map[int]*Slot{}, syncPending: map[string]bool{}, acks: map[string]management.SlotAck{},
		revoked: map[string]bool{}}
	h.add = h.addSlot
	return h
}

// HasState reports whether slot k has an enrolled identity.
func (h *SlotHost) HasState(k int) bool {
	_, err := os.Stat(SlotStatePath(h.dir, k))
	return err == nil
}

// Slot returns the running slot k or nil.
func (h *SlotHost) Slot(k int) *Slot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.slots[k]
}

// StartAll starts the given slots, slot 0 first. All estimates are registered first so that the first slot to plan
// already leaves room for the others. Slot 0 failing stops everything; any other slot that fails (e.g. a corrupt
// identity file) is logged and skipped so it cannot keep the main model down.
func (h *SlotHost) StartAll(ctx context.Context, specs []SlotSpec) error {
	h.mu.Lock()
	h.ctx = ctx
	h.mu.Unlock()
	for _, s := range specs {
		h.Ledger.Register(s.Index, s.Estimate)
	}
	sort.SliceStable(specs, func(i, j int) bool { return specs[i].Index < specs[j].Index })
	for _, s := range specs {
		if err := h.start(ctx, s); err != nil {
			if s.Index == 0 {
				h.StopAll()
				return err
			}
			slog.Error("model slot not started, skipped", "slot", s.Index, "error", err)
			h.Ledger.Remove(s.Index)
		}
	}
	return nil
}

func (h *SlotHost) start(ctx context.Context, s SlotSpec) error {
	engineURL, err := SlotEngineURL(h.engine, s.Index)
	if err != nil {
		return err
	}
	state := SlotStatePath(h.dir, s.Index)
	r, err := New(state, engineURL)
	if err != nil {
		return err
	}
	st, err := Load(state)
	if err != nil || st.Identity.Node.Connection != "outbound" {
		r.Close()
		return errors.New("outbound_identity_required")
	}
	node := st.Identity.Node
	r.Manager = NewModelManager(h.models, h.binary, engineURL, node.UpstreamModel, node.Capacity,
		WithRuntimeDir(filepath.Join(h.dir, "runtimes")), WithLedger(h.Ledger, s.Index),
		WithOnPlanned(func(c MemClaim) { h.rememberPlanned(s.Index, c) }))
	r.Manager.ExistingModel = s.ExistingModel
	work, cancel := context.WithCancel(ctx)
	slot := &Slot{Index: s.Index, Runner: r, cancel: cancel, done: make(chan struct{})}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		cancel()
		r.Close()
		return errors.New("host_stopped")
	}
	h.slots[s.Index] = slot
	h.mu.Unlock()
	if s.Index == 0 {
		r.SlotSync = func(grants []management.SlotGrant, revoked []string) { h.queueSync(r, grants, revoked) }
		r.SlotAcks, r.SlotAcked = h.slotAcks, h.slotAcked
	}
	go serveSlot(work, cancel, r, slot.done)
	return nil
}

// serveSlot runs heartbeats and the outbound connection of one node until ctx ends, then closes the runner.
func serveSlot(ctx context.Context, cancel context.CancelFunc, r *Runner, done chan struct{}) {
	defer close(done)
	heartbeatDone := make(chan struct{})
	go func() { defer close(heartbeatDone); r.RunHeartbeats(ctx, func(error) {}) }()
	r.RunOutbound(ctx, func(error) {})
	cancel()
	<-heartbeatDone
	r.Close()
}

// StopAll stops every slot, the companions first, and waits for their engines to exit.
func (h *SlotHost) StopAll() {
	h.mu.Lock()
	h.closed = true
	running := make([]*Slot, 0, len(h.slots))
	for _, s := range h.slots {
		running = append(running, s)
	}
	h.slots = map[int]*Slot{}
	h.mu.Unlock()
	sort.Slice(running, func(i, j int) bool { return running[i].Index > running[j].Index })
	for _, s := range running {
		s.cancel()
		<-s.done
		h.Ledger.Remove(s.Index)
	}
}

// footprintNextTo is the claim of the planned instances and whether they fit beside the memory the others hold.
// Only what is certain decides (an unknown KV size counts 0); the claim itself includes the generous guess, capped
// to the machine, so that the other slots leave room for it.
func footprintNextTo(profs []engine.Profile, modelBytes int64, meta *engine.ModelMeta, info, hw engine.HardwareInfo,
	others MemClaim) (claim MemClaim, fits bool) {
	certain := planFootprint(profs, modelBytes, meta, info, 0)
	claim = planFootprint(profs, modelBytes, meta, info, guessedKVBytesPerToken)
	if hw.RAMBytes > 0 {
		claim.RAM = min(claim.RAM, hw.RAMBytes)
	}
	if hw.VRAMBytes > 0 {
		claim.VRAM = min(claim.VRAM, hw.VRAMBytes)
	}
	// Compared with what is left, not with info: a fully taken machine must read as full, not as "unknown".
	tooBigRAM := hw.RAMBytes > 0 && certain.RAM > saturatingSub(hw.RAMBytes, others.RAM)
	tooBigVRAM := hw.VRAMBytes > 0 && certain.VRAM > saturatingSub(hw.VRAMBytes, others.VRAM)
	return claim, others == (MemClaim{}) || !(tooBigRAM || tooBigVRAM)
}
