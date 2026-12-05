package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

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

// exceeds reports whether the claim is larger than the memory the planner had left (unknown total = no limit).
func (c MemClaim) exceeds(info engine.HardwareInfo) bool {
	return (info.RAMBytes > 0 && c.RAM > info.RAMBytes) || (info.VRAMBytes > 0 && c.VRAM > info.VRAMBytes)
}

// MemoryLedger records what each slot of the agent occupies so that no start plans memory another slot already holds.
// Until a slot has planned its engine it counts with its estimate (e.g. the embedding model's fixed reserve).
type MemoryLedger struct {
	mu    sync.Mutex
	slots map[int]*ledgerEntry
}

type ledgerEntry struct {
	estimate, planned MemClaim
	hasPlanned        bool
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
		c := e.estimate
		if e.hasPlanned {
			c = e.planned
		}
		sum.RAM += c.RAM
		sum.VRAM += c.VRAM
	}
	return sum
}

// othersMemory is everything the planner of this manager must leave to other models; m.mu must be held.
func (m *ModelManager) othersMemory() MemClaim {
	c := MemClaim{RAM: m.reservedRAM, VRAM: m.reservedVRAM}
	if m.ledger != nil {
		o := m.ledger.Others(m.slot)
		c.RAM += o.RAM
		c.VRAM += o.VRAM
	}
	return c
}

// withoutMemory returns the hardware as the planner may use it after the other models took their share.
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

// planFootprint estimates the memory the planned instances occupy: weights plus KV cache per instance. What does
// not fit the accelerator spills to RAM, as llama.cpp does.
func planFootprint(profs []engine.Profile, modelBytes int64, meta *engine.ModelMeta, info engine.HardwareInfo) MemClaim {
	var total, gpu uint64
	for _, p := range profs {
		model := modelBytes
		if meta != nil {
			model += meta.ProjBytes
		}
		n := uint64(model + int64(p.Slots)*int64(p.CtxPerSlot)*meta.KVBytesPerToken(p.KVCacheType))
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
}

// NewSlotHost creates a host for the agent directory dir with the base engine URL, engine binary and model directory.
func NewSlotHost(dir, engineURL, binary, models string) *SlotHost {
	return &SlotHost{Ledger: &MemoryLedger{}, dir: dir, engine: engineURL, binary: binary, models: models, slots: map[int]*Slot{}}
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

// StartAll starts the given slots. All estimates are registered first so that the first slot to plan already
// leaves room for the others. A slot that fails to start stops the ones started before it.
func (h *SlotHost) StartAll(ctx context.Context, specs []SlotSpec) error {
	h.mu.Lock()
	h.ctx = ctx
	h.mu.Unlock()
	for _, s := range specs {
		h.Ledger.Register(s.Index, s.Estimate)
	}
	for _, s := range specs {
		if err := h.start(ctx, s); err != nil {
			h.StopAll()
			return err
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
		WithRuntimeDir(filepath.Join(h.dir, "runtimes")), WithLedger(h.Ledger, s.Index))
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
		r.SlotSync = func(ctx context.Context, grants []management.SlotGrant, revoked []string) {
			h.syncSlots(ctx, r, grants, revoked)
		}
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
