package engine

// HardwareInfo is the engine-relevant view of the host (decoupled from package agent).
type HardwareInfo struct {
	RAMBytes      uint64 // total system memory; 0 = unknown (RAM checks skipped)
	VRAMBytes     uint64 // total accelerator memory (unified-memory share on Apple Silicon); 0 = no GPU
	PhysicalCores int
	Backend       string   // Backend* constant of the detected accelerator; "" or cpu = none
	GPUVRAM       []uint64 // per-GPU memory in device order; empty when unknown
}

// Overrides carries operator choices. Zero values mean "decide automatically".
type Overrides struct {
	Slots      int  // >0 wins over the automatic choice (still clamped to engine limits)
	CtxPerSlot int  // >0 wins over the automatic choice
	MaxSlots   int  // >0 caps the automatic slot count (node capacity from config)
	ForceCPU   bool // plan asked for GPU "cpu"
}

const (
	gib             = int64(1) << 30
	vramReserve     = gib + gib/2 // 1.5 GiB for compute buffers and driver
	vramPerSlot     = 2 * gib     // VRAM budget per parallel slot
	ramHeadroom     = 2 * gib     // RAM kept free for OS + engine when RAM is used
	maxAutoGPUSlots = 16
	maxAutoCPUSlots = 4
	ctxGPU          = 32768 // enough for Claude Code style sessions
	ctxCPUOrSpill   = 16384
	ctxConstrained  = 8192
	spillSlots      = 2
)

// Auto picks a conservative profile from hardware and model size:
//   - CPU only (or ForceCPU): Slots = clamp(cores/4,1,4), 16384 ctx/slot, GPU "cpu".
//   - GPU, model fits: free = VRAM - model - 1.5 GiB; Slots = clamp(free/2GiB,1,16), 32768 ctx/slot.
//   - GPU, model larger than VRAM: GPU "auto" (--fit spills to RAM, MoE experts first), 2 slots, 16384 ctx.
//   - If RAM is known and RAM < model + 2 GiB in a case that uses RAM (CPU or spill):
//     1 slot, 8192 ctx and Constrained=true.
//
// Operator overrides win; MaxSlots only bounds the automatic slot count.
func Auto(h HardwareInfo, modelBytes int64, o Overrides) Profile {
	p := Profile{FlashAttn: true, KVCacheType: "q8_0", Threads: h.PhysicalCores}
	useGPU := !o.ForceCPU && h.VRAMBytes > 0 && h.Backend != "" && h.Backend != BackendCPU
	usesRAM := !useGPU
	if useGPU {
		p.Backend, p.GPU = h.Backend, "auto"
		free := int64(h.VRAMBytes) - modelBytes - vramReserve
		if free < 0 {
			p.Slots, p.CtxPerSlot = spillSlots, ctxCPUOrSpill
			usesRAM = true
		} else {
			p.Slots, p.CtxPerSlot = clamp(int(free/vramPerSlot), 1, 1, maxAutoGPUSlots), ctxGPU
		}
	} else {
		p.Backend, p.GPU = BackendCPU, "cpu"
		p.Slots, p.CtxPerSlot = clamp(h.PhysicalCores/4, 1, 1, maxAutoCPUSlots), ctxCPUOrSpill
	}
	if usesRAM && h.RAMBytes > 0 && int64(h.RAMBytes) < modelBytes+ramHeadroom {
		p.Slots, p.CtxPerSlot, p.Constrained = 1, ctxConstrained, true
	}
	if o.MaxSlots > 0 && p.Slots > o.MaxSlots {
		p.Slots = o.MaxSlots
	}
	if o.Slots > 0 {
		p.Slots = o.Slots
	}
	if o.CtxPerSlot > 0 {
		p.CtxPerSlot = o.CtxPerSlot
	}
	return Defaults(p)
}
