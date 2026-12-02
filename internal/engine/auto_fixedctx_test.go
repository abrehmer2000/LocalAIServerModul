package engine

import "testing"

func TestAutoFixedCtxRecomputesSlots(t *testing.T) {
	G := uint64(1) << 30
	g := int64(G)
	llama := &ModelMeta{KVElemsPerToken: 32 * 8 * 256, QuantizableKV: true, TrainCtx: 262144}
	gpu := HardwareInfo{VRAMBytes: 24 * G, PhysicalCores: 8, Backend: BackendCUDA}
	for _, tc := range []struct {
		name        string
		ctx         int
		slots       int
		constrained bool
	}{
		{"small ctx gets many slots", 8192, 16, false},
		{"64k", 65536, 2, false},
		{"128k", 131072, 1, false},
		{"does not fit at all", 131072, 1, true},
	} {
		hw := gpu
		if tc.constrained {
			hw.VRAMBytes = 16 * G
		}
		p := Auto(hw, 10*g, Overrides{Model: llama, CtxPerSlot: tc.ctx})
		if p.Slots != tc.slots || p.CtxPerSlot != tc.ctx || p.Constrained != tc.constrained {
			t.Errorf("%s: %+v", tc.name, p)
		}
	}
	// Explicit slots are never recomputed.
	if p := Auto(gpu, 10*g, Overrides{Model: llama, CtxPerSlot: 131072, Slots: 4}); p.Slots != 4 {
		t.Errorf("%+v", p)
	}
	// CPU: RAM bounds the slots for the forced context.
	cpu := HardwareInfo{PhysicalCores: 16, RAMBytes: 24 * G}
	if p := Auto(cpu, 10*g, Overrides{Model: llama, CtxPerSlot: 131072}); p.Slots != 1 {
		t.Errorf("%+v", p)
	}
}
