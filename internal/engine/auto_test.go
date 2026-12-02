package engine

import "testing"

func TestAuto(t *testing.T) {
	G := uint64(1) << 30
	g := int64(G)
	tests := []struct {
		name  string
		h     HardwareInfo
		model int64
		o     Overrides
		slots int
		ctx   int
		gpu   string
		be    string
		cons  bool
	}{
		{"cpu 16 cores", HardwareInfo{RAMBytes: 64 * G, PhysicalCores: 16}, 10 * g, Overrides{}, 4, 16384, "cpu", BackendCPU, false},
		{"cpu 4 cores", HardwareInfo{RAMBytes: 64 * G, PhysicalCores: 4}, 10 * g, Overrides{}, 1, 16384, "cpu", BackendCPU, false},
		{"cpu 64 cores capped", HardwareInfo{RAMBytes: 64 * G, PhysicalCores: 64}, 10 * g, Overrides{}, 4, 16384, "cpu", BackendCPU, false},
		{"cpu low ram", HardwareInfo{RAMBytes: 11 * G, PhysicalCores: 16}, 10 * g, Overrides{}, 1, 8192, "cpu", BackendCPU, true},
		{
			"gpu fits 24G",
			HardwareInfo{RAMBytes: 64 * G, VRAMBytes: 24 * G, PhysicalCores: 8, Backend: BackendCUDA},
			10 * g,
			Overrides{},
			6,
			32768,
			"auto",
			BackendCUDA,
			false,
		},
		{
			"gpu huge free capped 16",
			HardwareInfo{RAMBytes: 8 * G, VRAMBytes: 160 * G, PhysicalCores: 8, Backend: BackendCUDA},
			10 * g,
			Overrides{},
			16,
			32768,
			"auto",
			BackendCUDA,
			false,
		},
		{
			"gpu barely fits",
			HardwareInfo{VRAMBytes: 12 * G, PhysicalCores: 8, Backend: BackendROCm},
			10 * g,
			Overrides{},
			1,
			32768,
			"auto",
			BackendROCm,
			false,
		},
		{
			"gpu spill",
			HardwareInfo{RAMBytes: 64 * G, VRAMBytes: 8 * G, PhysicalCores: 8, Backend: BackendCUDA},
			20 * g,
			Overrides{},
			2,
			16384,
			"auto",
			BackendCUDA,
			false,
		},
		{
			"gpu spill low ram",
			HardwareInfo{RAMBytes: 16 * G, VRAMBytes: 8 * G, PhysicalCores: 8, Backend: BackendCUDA},
			20 * g,
			Overrides{},
			1,
			8192,
			"auto",
			BackendCUDA,
			true,
		},
		{
			"max slots cap",
			HardwareInfo{VRAMBytes: 24 * G, Backend: BackendCUDA},
			10 * g,
			Overrides{MaxSlots: 2},
			2,
			32768,
			"auto",
			BackendCUDA,
			false,
		},
		{
			"override wins",
			HardwareInfo{VRAMBytes: 24 * G, Backend: BackendCUDA},
			10 * g,
			Overrides{Slots: 3, CtxPerSlot: 4096, MaxSlots: 1},
			3,
			4096,
			"auto",
			BackendCUDA,
			false,
		},
		{
			"override clamped",
			HardwareInfo{PhysicalCores: 8},
			1 * g,
			Overrides{Slots: 1000, CtxPerSlot: 1 << 30},
			64,
			131072,
			"cpu",
			BackendCPU,
			false,
		},
		{
			"force cpu",
			HardwareInfo{VRAMBytes: 24 * G, PhysicalCores: 8, Backend: BackendCUDA},
			10 * g,
			Overrides{ForceCPU: true},
			2,
			16384,
			"cpu",
			BackendCPU,
			false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := Auto(tc.h, tc.model, tc.o)
			if p.Slots != tc.slots || p.CtxPerSlot != tc.ctx || p.GPU != tc.gpu || p.Backend != tc.be || p.Constrained != tc.cons {
				t.Fatalf("got %+v", p)
			}
		})
	}
}

func TestAutoWithModelMeta(t *testing.T) {
	G := uint64(1) << 30
	g := int64(G)
	// 32 layers * 8 kv heads * (128+128) = 65536 elements/token: 128 KiB f16, 68 KB q8_0.
	llama := &ModelMeta{KVElemsPerToken: 32 * 8 * 256, QuantizableKV: true, TrainCtx: 131072}
	if got := llama.KVBytesPerToken("f16"); got != 131072 {
		t.Fatal(got)
	}
	if got := llama.KVBytesPerToken("q8_0"); got != 69632 {
		t.Fatal(got)
	}
	// 24 GiB GPU, 10 GiB model: free 12.5 GiB; one 32768 ctx slot is 2.125 GiB -> 5 slots (heuristic said 6).
	gpu := HardwareInfo{VRAMBytes: 24 * G, PhysicalCores: 8, Backend: BackendCUDA}
	p := Auto(gpu, 10*g, Overrides{Model: llama})
	if p.Slots != 5 || p.CtxPerSlot != 32768 || p.KVCacheType != "q8_0" {
		t.Fatalf("%+v", p)
	}
	// Head dim 48: q8_0 is impossible, f16 is chosen and costs more memory.
	odd := &ModelMeta{KVElemsPerToken: llama.KVElemsPerToken, QuantizableKV: false}
	p = Auto(gpu, 10*g, Overrides{Model: odd})
	if p.KVCacheType != "f16" || p.Slots != 3 {
		t.Fatalf("%+v", p)
	}
	// Little free VRAM: one slot with the context that fits instead of the fixed 32768.
	p = Auto(HardwareInfo{VRAMBytes: 13 * G, Backend: BackendCUDA}, 10*g, Overrides{Model: llama})
	if p.Slots != 1 || p.CtxPerSlot >= 32768 || p.CtxPerSlot < 8192 {
		t.Fatalf("%+v", p)
	}
	// Context never exceeds the training context.
	small := &ModelMeta{KVElemsPerToken: 6 * 6 * 96, QuantizableKV: false, TrainCtx: 4096}
	p = Auto(HardwareInfo{PhysicalCores: 8, RAMBytes: 16 * G}, g/10, Overrides{Model: small})
	if p.CtxPerSlot != 4096 || p.KVCacheType != "f16" {
		t.Fatalf("%+v", p)
	}
	// CPU: RAM bounds the KV cache.
	p = Auto(HardwareInfo{PhysicalCores: 16, RAMBytes: 14 * G}, 10*g, Overrides{Model: llama})
	if p.Slots != 1 || p.CtxPerSlot < 8192 {
		t.Fatalf("%+v", p)
	}
	// nil metadata keeps the heuristic.
	if a, b := Auto(gpu, 10*g, Overrides{}), Auto(gpu, 10*g, Overrides{Model: nil}); a != b || a.Slots != 6 {
		t.Fatal(a, b)
	}
}
