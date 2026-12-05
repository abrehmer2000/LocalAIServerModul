// Package engine builds llama-server command lines from a hardware-neutral profile.
// It never executes anything; callers own process lifecycle.
package engine

import (
	"runtime"
	"strconv"

	"localaiserver/internal/management"
)

// Backend values reported in management.Report.Backend.
const (
	BackendCPU    = management.BackendCPU
	BackendCUDA   = management.BackendCUDA
	BackendROCm   = management.BackendROCm
	BackendVulkan = management.BackendVulkan
	BackendMetal  = management.BackendMetal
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

	// CacheReuse is llama-server --cache-reuse: min chunk size (tokens) for
	// reusing KV chunks of shifted prompt prefixes. 0 = default 256; negative = disabled.
	CacheReuse int

	MMProj    string // --mmproj: multimodal projector file; enables image input
	Embedding bool   // --embeddings: serve /v1/embeddings only
	Pooling   string // --pooling for embeddings; "" = the model default

	Device string // optional llama.cpp --device (e.g. "CUDA1") pinning the process to one GPU

	// Informational, set by Auto; ignored by Args.
	Backend     string // Backend* constant the profile targets
	Constrained bool   // RAM too small for comfortable operation
}

// Limits applied by Defaults.
const (
	maxSlots      = management.MaxSlots
	minCtxPerSlot = management.MinCtxPerSlot
	maxCtxPerSlot = management.MaxCtxPerSlot
	maxTotalCtx   = 1048576
)

// PhysicalCores estimates the physical core count: NumCPU/2 when at least 4
// logical CPUs exist (assumes SMT), otherwise NumCPU. Always >= 1.
func PhysicalCores() int {
	n := runtime.NumCPU()
	if n >= 4 {
		n /= 2
	}
	if n < 1 {
		n = 1
	}
	return n
}

// Defaults returns p with defaults applied and values clamped.
// FlashAttn is taken as given (false means disabled); callers set it explicitly.
func Defaults(p Profile) Profile {
	p.Slots = clamp(p.Slots, 1, 1, maxSlots)
	p.CtxPerSlot = clamp(p.CtxPerSlot, 8192, minCtxPerSlot, maxCtxPerSlot)
	if p.Threads <= 0 {
		p.Threads = PhysicalCores()
	}
	if p.GPU != "cpu" {
		p.GPU = "auto"
	}
	switch p.KVCacheType {
	case "f16", "q8_0", "q4_0":
	default:
		p.KVCacheType = "q8_0"
	}
	if p.CacheReuse == 0 {
		p.CacheReuse = 256
	}
	if p.CPUMoE < 0 {
		p.CPUMoE = 0
	}
	return p
}

func clamp(v, def, lo, hi int) int {
	if v == 0 {
		v = def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Args returns deterministic llama-server arguments for the given model file,
// public alias and listen address. Defaults are applied to p first.
func Args(p Profile, model, alias, host, port string) []string {
	p = Defaults(p)
	ctx := p.Slots * p.CtxPerSlot
	if ctx > maxTotalCtx {
		ctx = maxTotalCtx
	}
	a := []string{"--model", model, "--alias", alias, "--host", host, "--port", port,
		"--ctx-size", strconv.Itoa(ctx), "--parallel", strconv.Itoa(p.Slots), "--kv-unified"}
	if p.CacheReuse > 0 {
		a = append(a, "--cache-reuse", strconv.Itoa(p.CacheReuse))
	}
	if p.FlashAttn {
		a = append(a, "-fa", "on")
	}
	a = append(a, "--cache-type-k", p.KVCacheType, "--cache-type-v", p.KVCacheType,
		"--threads", strconv.Itoa(p.Threads), "--threads-batch", strconv.Itoa(p.Threads))
	if p.GPU == "cpu" {
		a = append(a, "--n-gpu-layers", "0", "--fit", "off")
	} else {
		// Verbosity 4 (trace) makes llama-server log "offloaded N/M layers to GPU", which the agent reports; prompt tokens only
		// appear at 5 (debug), and the agent stops reading the output once the engine listens.
		a = append(a, "--fit", "on", "--log-verbosity", "4")
	}
	if p.Device != "" {
		a = append(a, "--device", p.Device)
	}
	if p.CPUMoE > 0 {
		a = append(a, "--n-cpu-moe", strconv.Itoa(p.CPUMoE))
	}
	if p.Embedding {
		a = append(a, "--embeddings")
		if p.Pooling != "" {
			a = append(a, "--pooling", p.Pooling)
		}
		return append(a, "--metrics")
	}
	if p.MMProj != "" {
		a = append(a, "--mmproj", p.MMProj)
	}
	return append(a, "--jinja", "--metrics")
}
