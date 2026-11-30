package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RuntimeEnvironment makes bundled shared libraries discoverable without
// modifying system-wide loader configuration. Preserve accelerator/driver paths.
func RuntimeEnvironment(binary string) []string {
	key := "LD_LIBRARY_PATH"
	if runtime.GOOS == "windows" {
		key = "PATH"
	} else if runtime.GOOS == "darwin" {
		key = "DYLD_LIBRARY_PATH"
	}
	prefix := filepath.Dir(binary)
	// CUDA enumerates GPUs fastest-first by default; PCI_BUS_ID makes CUDAn match nvidia-smi's index order,
	// which the instance plan (one engine per GPU, device index = nvidia-smi index) relies on.
	// ROCm: rocm-smi card order is assumed to match HIP device order (there is no reliable env equivalent).
	env := append(os.Environ(), "CUDA_DEVICE_ORDER=PCI_BUS_ID")
	for i, value := range env {
		parts := strings.SplitN(value, "=", 2)
		if strings.EqualFold(parts[0], key) {
			env[i] = key + "=" + prefix + string(os.PathListSeparator) + parts[1]
			return env
		}
	}
	return append(env, key+"="+prefix)
}
