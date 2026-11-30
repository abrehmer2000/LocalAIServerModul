// Package engine builds llama-server command lines from a hardware-neutral profile.
// It never executes anything; callers own process lifecycle.
package engine

// Backend values reported in management.Report.Backend.
const (
	BackendCPU    = "cpu"
	BackendCUDA   = "cuda"
	BackendROCm   = "rocm"
	BackendVulkan = "vulkan"
	BackendMetal  = "metal"
)

// Profile describes how one llama-server process should run.
// Zero values select safe defaults (see Defaults).
type Profile struct {
	Slots       int    // parallel request slots (--parallel)
	CtxPerSlot  int    // context tokens per slot; total --ctx-size = Slots*CtxPerSlot
	Threads     int    // CPU threads for generation; 0 = physical cores
	GPU         string // "auto" (fit layers to free VRAM) or "cpu" (no offload)
	KVCacheType string // "f16", "q8_0" or "q4_0"; default q8_0
	FlashAttn   bool   // -fa on
	CPUMoE      int    // optional --n-cpu-moe override; 0 = let --fit decide
}

// Args returns llama-server arguments for the given model file, public alias and listen address.
// Implemented in WP2.
func Args(p Profile, model, alias, host, port string) []string {
	panic("engine.Args: not implemented (WP2)")
}
