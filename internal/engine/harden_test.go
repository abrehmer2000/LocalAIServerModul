package engine

import "testing"

func TestAutoOverflowFallsBack(t *testing.T) {
	huge := &ModelMeta{KVElemsPerToken: 1 << 62, QuantizableKV: true, TrainCtx: 1 << 14}
	gpu := HardwareInfo{RAMBytes: 64 << 30, VRAMBytes: 24 << 30, Backend: "cuda", PhysicalCores: 8}
	cpu := HardwareInfo{RAMBytes: 64 << 30, PhysicalCores: 8}
	for _, hw := range []HardwareInfo{gpu, cpu} {
		p := Auto(hw, 4<<30, Overrides{Model: huge}) // must not panic
		if p.Slots < 1 || p.CtxPerSlot < 1 {
			t.Fatal(p)
		}
	}
	// bytesPerToken*wantCtx = 2^64 would wrap to exactly 0
	if s, c, ok := fitKV(1<<40, 1<<50, 4, 1<<14, 8192); s != 1 || c != 8192 || ok {
		t.Fatal(s, c, ok)
	}
}
