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

	// Model describes the model file when its metadata could be read; nil selects the fixed heuristics.
	Model *ModelMeta
}

// ModelMeta is what Auto needs to know about a model to size the KV cache.
type ModelMeta struct {
	KVElemsPerToken int64 // layers * kv_heads * (key_dim + value_dim); 0 = unknown
	QuantizableKV   bool  // head dimensions are multiples of 32, so q8_0/q4_0 KV types can be used
	TrainCtx        int   // training context length; 0 = unknown
}

// kvBytesPerElem is the storage cost of one KV element: f16 = 2 bytes, q8_0 = 34 bytes per 32 elements,
// q4_0 = 18 bytes per 32 elements.
func kvBytesPerElem(kvType string) float64 {
	switch kvType {
	case "q8_0":
		return 34.0 / 32
	case "q4_0":
		return 18.0 / 32
	}
	return 2
}

// KVBytesPerToken returns the KV cache bytes one token needs with the given cache type
// (2 * layers * kv_heads * head_dim * bytes per element), or 0 when unknown.
func (m *ModelMeta) KVBytesPerToken(kvType string) int64 {
	if m == nil || m.KVElemsPerToken <= 0 {
		return 0
	}
	f := float64(m.KVElemsPerToken) * kvBytesPerElem(kvType)
	if !(f >= 1) || f > 1<<50 {
		return 0 // implausible: treat as unknown
	}
	return int64(f)
}

// fitKV chooses slots and per-slot context so that slots*ctx*bytesPerToken fits budget. The wanted values are
// kept when they fit; otherwise slots are reduced first, then the context of the single remaining slot.
// ok is false when even minCtx tokens in one slot do not fit (the caller then uses minCtx and flags it).
func fitKV(budget, bytesPerToken int64, wantSlots, wantCtx, minCtx int) (slots, ctx int, ok bool) {
	if bytesPerToken <= 0 || wantCtx <= 0 {
		return 1, minCtx, false
	}
	// bytesPerToken*wantCtx is never formed unchecked: compare via division.
	if bytesPerToken <= max(budget, 0)/int64(wantCtx) {
		perSlot := bytesPerToken * int64(wantCtx) // <= budget, cannot overflow
		return clamp(int(budget/perSlot), 1, 1, wantSlots), wantCtx, true
	}
	fit := int(max(budget, 0) / bytesPerToken)
	if fit < minCtx {
		return 1, minCtx, false
	}
	return 1, fit, true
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
//
// When Overrides.Model carries KV metadata the 2 GiB-per-slot and fixed-context heuristics are replaced by
// the measured cost: kvPerToken = 2 * layers * kv_heads * head_dim * bytesPerElement(kvType), the context is
// capped at the training context, and slots*ctx is fitted into the free memory (VRAM after model and reserve;
// RAM after model and headroom when RAM is used). The KV type is q8_0 when head dims are multiples of 32,
// else f16.
//   - GPU, model larger than VRAM: GPU "auto" (--fit spills to RAM, MoE experts first), 2 slots, 16384 ctx.
//   - If RAM is known and RAM < model + 2 GiB in a case that uses RAM (CPU or spill):
//     1 slot, 8192 ctx and Constrained=true.
//
// Operator overrides win; MaxSlots only bounds the automatic slot count.
func Auto(h HardwareInfo, modelBytes int64, o Overrides) Profile {
	p := Profile{FlashAttn: true, KVCacheType: "q8_0", Threads: h.PhysicalCores}
	meta := o.Model
	if meta != nil && !meta.QuantizableKV {
		p.KVCacheType = "f16" // llama-server rejects block-quantised KV for head dims not divisible by 32
	}
	bpt := meta.KVBytesPerToken(p.KVCacheType)
	wantCtx := func(def int) int {
		if bpt > 0 && meta.TrainCtx > 0 && meta.TrainCtx < def {
			return meta.TrainCtx
		}
		return def
	}
	useGPU := !o.ForceCPU && h.VRAMBytes > 0 && h.Backend != "" && h.Backend != BackendCPU
	usesRAM := !useGPU
	if useGPU {
		p.Backend, p.GPU = h.Backend, "auto"
		free := int64(h.VRAMBytes) - modelBytes - vramReserve
		switch {
		case free < 0:
			p.Slots, p.CtxPerSlot = spillSlots, wantCtx(ctxCPUOrSpill)
			usesRAM = true
		case bpt > 0:
			var fits bool
			p.Slots, p.CtxPerSlot, fits = fitKV(free, bpt, maxAutoGPUSlots, wantCtx(ctxGPU), ctxConstrained)
			usesRAM = !fits // the KV cache that does not fit VRAM spills to RAM
		default:
			p.Slots, p.CtxPerSlot = clamp(int(free/vramPerSlot), 1, 1, maxAutoGPUSlots), ctxGPU
		}
	} else {
		p.Backend, p.GPU = BackendCPU, "cpu"
		p.Slots, p.CtxPerSlot = clamp(h.PhysicalCores/4, 1, 1, maxAutoCPUSlots), wantCtx(ctxCPUOrSpill)
		if bpt > 0 && h.RAMBytes > 0 {
			if free := int64(h.RAMBytes) - modelBytes - ramHeadroom; free > 0 {
				var fits bool
				p.Slots, p.CtxPerSlot, fits = fitKV(free, bpt, p.Slots, p.CtxPerSlot, ctxConstrained)
				p.Constrained = !fits
			}
		}
	}
	if usesRAM && h.RAMBytes > 0 && int64(h.RAMBytes) < modelBytes+ramHeadroom {
		p.Slots, p.CtxPerSlot, p.Constrained = 1, min(ctxConstrained, wantCtx(ctxConstrained)), true
	}
	if o.CtxPerSlot > 0 && o.Slots == 0 && bpt > 0 {
		// Fixed context, automatic slots: size the slots for the forced context, not for the default one.
		budget, wantSlots := int64(-1), maxAutoGPUSlots
		if useGPU && int64(h.VRAMBytes)-modelBytes-vramReserve >= 0 {
			budget = int64(h.VRAMBytes) - modelBytes - vramReserve
		} else if h.RAMBytes > 0 {
			budget = int64(h.RAMBytes) - modelBytes - ramHeadroom
			if !useGPU {
				wantSlots = clamp(h.PhysicalCores/4, 1, 1, maxAutoCPUSlots)
			}
		}
		if budget >= 0 {
			n, c, ok := fitKV(budget, bpt, wantSlots, o.CtxPerSlot, ctxConstrained)
			if ok && c == o.CtxPerSlot {
				p.Slots = n
			} else {
				p.Slots, p.Constrained = 1, true
			}
		}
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
