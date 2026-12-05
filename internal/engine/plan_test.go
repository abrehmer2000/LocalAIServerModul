package engine

import (
	"slices"
	"testing"
)

func TestArgsDevice(t *testing.T) {
	a := Args(Profile{Device: "CUDA1"}, "m.gguf", "alias", "127.0.0.1", "8083")
	i := slices.Index(a, "--device")
	if i < 0 || a[i+1] != "CUDA1" || slices.Contains(Args(Profile{}, "m", "a", "h", "1"), "--device") {
		t.Fatal(a)
	}
}

func TestPlanInstances(t *testing.T) {
	const g = uint64(1) << 30
	two := HardwareInfo{VRAMBytes: 48 * g, GPUVRAM: []uint64{24 * g, 24 * g}, Backend: BackendCUDA, PhysicalCores: 8}
	ps := PlanInstances(two, 16*int64(g), Overrides{})
	if len(ps) != 2 || ps[0].Device != "CUDA0" || ps[1].Device != "CUDA1" {
		t.Fatalf("%+v", ps)
	}
	if ps := PlanInstances(two, 40*int64(g), Overrides{}); len(ps) != 1 || ps[0].Device != "" {
		t.Fatalf("large model %+v", ps)
	}
	if ps := PlanInstances(two, 16*int64(g), Overrides{ForceCPU: true}); len(ps) != 1 {
		t.Fatal("cpu forced")
	}
	if ps := PlanInstances(HardwareInfo{Backend: BackendCPU, PhysicalCores: 8}, 4*int64(g), Overrides{}); len(ps) != 1 {
		t.Fatal("cpu")
	}
	one := HardwareInfo{VRAMBytes: 24 * g, GPUVRAM: []uint64{24 * g}, Backend: BackendCUDA}
	if ps := PlanInstances(one, 4*int64(g), Overrides{}); len(ps) != 1 {
		t.Fatal("single gpu")
	}
	// A projector that tips the model over the GPU limit falls back to the single spanning instance.
	if ps := PlanInstances(two, 16*int64(g), Overrides{Model: &ModelMeta{ProjBytes: 10 * int64(g)}}); len(ps) != 1 {
		t.Fatalf("projector not counted: %+v", ps)
	}
	amd := HardwareInfo{VRAMBytes: 48 * g, GPUVRAM: []uint64{24 * g, 24 * g}, Backend: BackendROCm}
	if ps := PlanInstances(amd, 8*int64(g), Overrides{MaxSlots: 4}); len(ps) != 2 || ps[1].Device != "ROCm1" || ps[0].Slots > 2 {
		t.Fatalf("%+v", ps)
	}
}
