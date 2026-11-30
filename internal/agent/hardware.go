package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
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
}

// Info converts to the engine's input type.
func (h Hardware) Info() engine.HardwareInfo {
	return engine.HardwareInfo{RAMBytes: h.RAMBytes, VRAMBytes: h.VRAMBytes, PhysicalCores: h.PhysicalCores, Backend: h.Backend}
}

// detectHardware is a variable so tests can inject hardware.
var detectHardware = realDetectHardware

// appleUnifiedShare is the fraction of unified memory assumed usable as VRAM
// (Metal's default working-set limit is roughly two thirds to three quarters).
const appleUnifiedShare = 0.70

func realDetectHardware() Hardware {
	h := Hardware{PhysicalCores: engine.PhysicalCores(), Backend: engine.BackendCPU}
	h.RAMBytes = detectRAM()
	if name, vram := detectNvidia(); vram > 0 {
		h.GPU, h.VRAMBytes, h.Backend = name, vram, engine.BackendCUDA
	} else if name, vram := detectAMD(); vram > 0 {
		h.GPU, h.VRAMBytes, h.Backend = name, vram, engine.BackendROCm
	} else if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && h.RAMBytes > 0 {
		h.GPU, h.VRAMBytes, h.Backend = "Apple Silicon", uint64(float64(h.RAMBytes)*appleUnifiedShare), engine.BackendMetal
	}
	return h
}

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

func detectNvidia() (string, uint64) {
	return parseNvidiaSMI(runTool("nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"))
}

func detectAMD() (string, uint64) {
	return parseRocmSMI(runTool("rocm-smi", "--showmeminfo", "vram", "--json"))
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

// parseNvidiaSMI parses "name, MiB" CSV lines: total VRAM of all GPUs, name of the first, count prefix.
func parseNvidiaSMI(out string) (string, uint64) {
	var first string
	var count int
	var total uint64
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		i := strings.LastIndex(line, ",")
		if i < 0 {
			continue
		}
		mib, err := strconv.ParseUint(strings.TrimSpace(line[i+1:]), 10, 64)
		if err != nil || mib == 0 || mib > 1<<24 {
			continue
		}
		if count == 0 {
			first = line[:i]
		}
		count++
		total += mib << 20
	}
	if count == 0 {
		return "", 0
	}
	return gpuLabel(first, count), total
}

// parseRocmSMI parses `rocm-smi --showmeminfo vram --json`: {"card0":{"VRAM Total Memory (B)":"..."}}.
func parseRocmSMI(out string) (string, uint64) {
	var cards map[string]json.RawMessage
	if json.Unmarshal([]byte(out), &cards) != nil {
		return "", 0
	}
	var count int
	var total uint64
	for key, raw := range cards {
		if !strings.HasPrefix(key, "card") {
			continue
		}
		var fields map[string]string
		if json.Unmarshal(raw, &fields) != nil {
			continue
		}
		if v, err := strconv.ParseUint(fields["VRAM Total Memory (B)"], 10, 64); err == nil && v > 0 {
			count++
			total += v
		}
	}
	if count == 0 {
		return "", 0
	}
	return gpuLabel("AMD GPU", count), total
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
