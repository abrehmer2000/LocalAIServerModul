package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"localaiserver/internal/engine"
)

// Hardware is the detected host capability. Fields are zero when unknown.
type Hardware struct {
	RAMBytes      uint64
	VRAMBytes     uint64 // sum over all GPUs; on Apple Silicon 70% of RAM (unified memory)
	GPU           string // sanitized display name, e.g. "2x RTX 4090"
	Backend       string // engine.Backend*
	PhysicalCores int
	GPUs          []GPU // per-device details in device order (llama.cpp index)
}

// GPU is one accelerator device.
type GPU struct {
	Name      string
	VRAMBytes uint64
}

// Info converts to the engine's input type.
func (h Hardware) Info() engine.HardwareInfo {
	info := engine.HardwareInfo{RAMBytes: h.RAMBytes, VRAMBytes: h.VRAMBytes, PhysicalCores: h.PhysicalCores, Backend: h.Backend}
	for _, g := range h.GPUs {
		info.GPUVRAM = append(info.GPUVRAM, g.VRAMBytes)
	}
	return info
}

// appleUnifiedShare is the fraction of unified memory assumed usable as VRAM
// (Metal's default working-set limit is roughly two thirds to three quarters).
const appleUnifiedShare = 0.70

// detectHardware probes the host; models gets it through a field so tests can inject hardware.
func detectHardware() Hardware {
	h := Hardware{PhysicalCores: engine.PhysicalCores(), Backend: engine.BackendCPU}
	h.RAMBytes = detectRAM()
	if gpus := parseNvidiaGPUs(runTool("nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")); len(gpus) > 0 {
		h.setGPUs(gpus, engine.BackendCUDA)
	} else if gpus := parseRocmGPUs(
		runTool("rocm-smi", "--showmeminfo", "vram", "--json"), runTool("rocm-smi", "--showproductname", "--json"),
	); len(gpus) > 0 {
		h.setGPUs(gpus, engine.BackendROCm)
	} else if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && h.RAMBytes > 0 {
		name := parseAppleBrand(runTool("sysctl", "-n", "machdep.cpu.brand_string"))
		vram := uint64(float64(h.RAMBytes) * appleUnifiedShare)
		h.GPU, h.VRAMBytes, h.Backend = name, vram, engine.BackendMetal
		h.GPUs = []GPU{{Name: name, VRAMBytes: vram}}
	} else if os.Getenv(assumeVulkanEnv) == "1" && h.RAMBytes > 0 {
		slog.Warn(assumeVulkanEnv + " is set: pretending to have a Vulkan GPU with half of the RAM as VRAM (test use only)")
		h.setGPUs([]GPU{{Name: "Vulkan (Test)", VRAMBytes: h.RAMBytes / 2}}, engine.BackendVulkan)
	}
	return h
}

// assumeVulkanEnv makes the agent treat the host as having a Vulkan GPU (half of the RAM as VRAM). TEST ONLY:
// CI sets it to exercise the GPU path with a software Vulkan device (lavapipe), which no vendor tool reports.
// On a real host it invents VRAM, so it is logged loudly.
const assumeVulkanEnv = "KI_BASIS_ASSUME_VULKAN"

// runTool runs a tool with a 3s timeout and bounded output; any failure yields "".
func runTool(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil || len(out) > 1<<16 {
		return ""
	}
	return string(out)
}

func (h *Hardware) setGPUs(gpus []GPU, backend string) {
	h.GPUs, h.Backend = gpus, backend
	for _, g := range gpus {
		h.VRAMBytes += g.VRAMBytes
	}
	h.GPU = gpuLabel(gpus[0].Name, len(gpus))
}

// parseAppleBrand sanitizes `sysctl -n machdep.cpu.brand_string` ("Apple M2 Pro"); generic name on failure.
func parseAppleBrand(out string) string {
	if n := sanitizeGPUName(out); strings.HasPrefix(n, "Apple") {
		return n
	}
	return "Apple Silicon"
}

// sanitizeGPUName keeps printable ASCII, at most 64 characters.
func sanitizeGPUName(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if b.Len() >= 64 {
			break
		}
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func gpuLabel(first string, count int) string {
	first = sanitizeGPUName(first)
	if count > 1 {
		return sanitizeGPUName(fmt.Sprintf("%dx %s", count, first))
	}
	return first
}

// parseNvidiaGPUs parses "name, MiB" CSV lines into per-GPU entries.
func parseNvidiaGPUs(out string) []GPU {
	var gpus []GPU
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		i := strings.LastIndex(line, ",")
		if i < 0 {
			continue
		}
		mib, err := strconv.ParseUint(strings.TrimSpace(line[i+1:]), 10, 64)
		if err != nil || mib == 0 || mib > 1<<24 {
			continue
		}
		gpus = append(gpus, GPU{Name: sanitizeGPUName(line[:i]), VRAMBytes: mib << 20})
	}
	return gpus
}

// parseRocmGPUs parses `rocm-smi --showmeminfo vram --json` ({"card0":{"VRAM Total Memory (B)":"..."}}) and
// optionally `--showproductname --json` ({"card0":{"Card Series":"..."}}) for names.
func parseRocmGPUs(meminfo, products string) []GPU {
	var cards map[string]json.RawMessage
	if json.Unmarshal([]byte(meminfo), &cards) != nil {
		return nil
	}
	names := map[string]string{}
	var prods map[string]map[string]any
	if json.Unmarshal([]byte(products), &prods) == nil {
		for k, f := range prods {
			for _, field := range []string{"Card Series", "Card series", "Card Model"} {
				if s, ok := f[field].(string); ok && sanitizeGPUName(s) != "" {
					names[k] = sanitizeGPUName(s)
					break
				}
			}
		}
	}
	type card struct {
		idx  int
		vram uint64
		key  string
	}
	var found []card
	for key, raw := range cards {
		idx, err := strconv.Atoi(strings.TrimPrefix(key, "card"))
		if !strings.HasPrefix(key, "card") || err != nil || idx < 0 {
			continue
		}
		var fields map[string]string
		if json.Unmarshal(raw, &fields) != nil {
			continue
		}
		if v, err := strconv.ParseUint(fields["VRAM Total Memory (B)"], 10, 64); err == nil && v > 0 {
			found = append(found, card{idx, v, key})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].idx < found[j].idx })
	gpus := make([]GPU, len(found))
	for i, c := range found {
		name := names[c.key]
		if name == "" {
			name = "AMD GPU"
		}
		gpus[i] = GPU{Name: name, VRAMBytes: c.vram}
	}
	return gpus
}

// parseMeminfo extracts MemTotal (kB) from /proc/meminfo content.
func parseMeminfo(s string) uint64 {
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				if kb, err := strconv.ParseUint(f[1], 10, 64); err == nil {
					return kb << 10
				}
			}
		}
	}
	return 0
}
