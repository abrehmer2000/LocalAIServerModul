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
		{"gpu fits 24G", HardwareInfo{RAMBytes: 64 * G, VRAMBytes: 24 * G, PhysicalCores: 8, Backend: BackendCUDA}, 10 * g, Overrides{}, 6, 32768, "auto", BackendCUDA, false},
		{"gpu huge free capped 16", HardwareInfo{RAMBytes: 8 * G, VRAMBytes: 160 * G, PhysicalCores: 8, Backend: BackendCUDA}, 10 * g, Overrides{}, 16, 32768, "auto", BackendCUDA, false},
		{"gpu barely fits", HardwareInfo{VRAMBytes: 12 * G, PhysicalCores: 8, Backend: BackendROCm}, 10 * g, Overrides{}, 1, 32768, "auto", BackendROCm, false},
		{"gpu spill", HardwareInfo{RAMBytes: 64 * G, VRAMBytes: 8 * G, PhysicalCores: 8, Backend: BackendCUDA}, 20 * g, Overrides{}, 2, 16384, "auto", BackendCUDA, false},
		{"gpu spill low ram", HardwareInfo{RAMBytes: 16 * G, VRAMBytes: 8 * G, PhysicalCores: 8, Backend: BackendCUDA}, 20 * g, Overrides{}, 1, 8192, "auto", BackendCUDA, true},
		{"max slots cap", HardwareInfo{VRAMBytes: 24 * G, Backend: BackendCUDA}, 10 * g, Overrides{MaxSlots: 2}, 2, 32768, "auto", BackendCUDA, false},
		{"override wins", HardwareInfo{VRAMBytes: 24 * G, Backend: BackendCUDA}, 10 * g, Overrides{Slots: 3, CtxPerSlot: 4096, MaxSlots: 1}, 3, 4096, "auto", BackendCUDA, false},
		{"override clamped", HardwareInfo{PhysicalCores: 8}, 1 * g, Overrides{Slots: 1000, CtxPerSlot: 1 << 30}, 64, 131072, "cpu", BackendCPU, false},
		{"force cpu", HardwareInfo{VRAMBytes: 24 * G, PhysicalCores: 8, Backend: BackendCUDA}, 10 * g, Overrides{ForceCPU: true}, 2, 16384, "cpu", BackendCPU, false},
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
