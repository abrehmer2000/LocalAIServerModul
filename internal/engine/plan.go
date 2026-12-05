package engine

import "strconv"

// deviceName returns the llama.cpp device name for GPU index i, or "" if the backend has no pinning scheme.
func deviceName(backend string, i int) string {
	switch backend {
	case BackendCUDA:
		return "CUDA" + strconv.Itoa(i)
	case BackendROCm:
		return "ROCm" + strconv.Itoa(i)
	}
	return ""
}

// PlanInstances decides how many llama-server processes to run and returns one profile per process.
// With >=2 GPUs of a pinnable backend where the model plus the VRAM reserve fits into the smallest
// GPU, it returns one profile per GPU (Device set, sized for that GPU). Otherwise one profile
// spanning all devices. A MaxSlots cap is split across instances; Slots/CtxPerSlot overrides apply per instance.
func PlanInstances(h HardwareInfo, modelBytes int64, o Overrides) []Profile {
	if o.Model != nil {
		modelBytes += o.Model.ProjBytes // the projector sits in memory next to the weights
	}
	n := len(h.GPUVRAM)
	if o.ForceCPU || n < 2 || deviceName(h.Backend, 0) == "" || modelBytes <= 0 {
		return []Profile{Auto(h, modelBytes, o)}
	}
	smallest := h.GPUVRAM[0]
	for _, v := range h.GPUVRAM {
		if v < smallest {
			smallest = v
		}
	}
	if modelBytes+vramReserve > int64(smallest) {
		return []Profile{Auto(h, modelBytes, o)}
	}
	if o.MaxSlots > 0 {
		o.MaxSlots = (o.MaxSlots + n - 1) / n
	}
	out := make([]Profile, n)
	for i, v := range h.GPUVRAM {
		g := h
		g.VRAMBytes, g.GPUVRAM = v, nil
		out[i] = Auto(g, modelBytes, o)
		out[i].Device = deviceName(h.Backend, i)
	}
	return out
}
