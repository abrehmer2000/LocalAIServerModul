package hardware

import (
	"bufio"
	"context"
	"os/exec"
	"strconv"
	"strings"
)

// nvidiaGPUs asks nvidia-smi, which ships with every NVIDIA driver. Without
// the tool or a driver there is nothing the CUDA engine could use anyway.
func nvidiaGPUs(ctx context.Context) []GPU {
	out, err := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=name,memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
	}
	return parseNvidiaSMI(string(out))
}

// parseNvidiaSMI reads lines such as "NVIDIA GeForce RTX 4090, 24564"
// (memory in MiB). Malformed lines are skipped.
func parseNvidiaSMI(output string) []GPU {
	var gpus []GPU
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		name, memory, ok := strings.Cut(scanner.Text(), ",")
		if !ok {
			continue
		}
		mib, err := strconv.ParseUint(strings.TrimSpace(memory), 10, 64)
		if err != nil || strings.TrimSpace(name) == "" {
			continue
		}
		gpus = append(gpus, GPU{Name: strings.TrimSpace(name), MemoryBytes: mib << 20})
	}
	return gpus
}
