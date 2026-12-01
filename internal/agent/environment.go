package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// childEnvNames are the variables an engine child may inherit; childEnvPrefixes are inherited by prefix.
// Everything else (proxy credentials, API keys, cloud tokens ...) is deliberately not passed on.
var (
	childEnvNames = []string{
		"PATH", "HOME", "USERPROFILE", "TMP", "TEMP", "TMPDIR", "LANG", "LC_ALL", "USER", "LOGNAME",
		"LD_LIBRARY_PATH", "LIBRARY_PATH", "DYLD_LIBRARY_PATH", "DYLD_FALLBACK_LIBRARY_PATH",
		"SystemRoot", "SystemDrive", "windir", "ComSpec", "ProgramData", "ProgramFiles", "APPDATA", "LOCALAPPDATA",
		"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "XDG_RUNTIME_DIR",
	}
	childEnvPrefixes = []string{"CUDA_", "HIP_", "ROCR_", "HSA_", "GGML_", "VK_", "NVIDIA_", "OMP_", "LLAMA_"}
)

func childEnvAllowed(name string) bool {
	for _, n := range childEnvNames {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	upper := strings.ToUpper(name)
	for _, p := range childEnvPrefixes {
		if strings.HasPrefix(upper, p) {
			return true
		}
	}
	return false
}

// RuntimeEnvironment builds the environment of an engine child process: a minimal allow-list of the
// current environment (never the whole of it, so secrets stay out) with the binary's directory prepended to
// the shared-library path so bundled libraries are found without modifying system-wide loader configuration.
// Accelerator and driver variables (CUDA_*, HIP_*, ROCR_*, GGML_* ...) are preserved.
func RuntimeEnvironment(binary string) []string {
	return runtimeEnvironment(binary, os.Environ())
}

func runtimeEnvironment(binary string, environ []string) []string {
	key := "LD_LIBRARY_PATH"
	if runtime.GOOS == "windows" {
		key = "PATH"
	} else if runtime.GOOS == "darwin" {
		key = "DYLD_LIBRARY_PATH"
	}
	prefix := filepath.Dir(binary)
	if abs, err := filepath.Abs(prefix); err == nil {
		prefix = abs
	}
	var env []string
	libSet := false
	for _, value := range environ {
		name, val, ok := strings.Cut(value, "=")
		if !ok || name == "" || !childEnvAllowed(name) || strings.EqualFold(name, "CUDA_DEVICE_ORDER") {
			continue
		}
		if strings.EqualFold(name, key) {
			// Empty elements of a path list mean the current directory; drop them.
			sep := string(os.PathListSeparator)
			parts := []string{prefix}
			for _, p := range strings.Split(val, sep) {
				if p != "" {
					parts = append(parts, p)
				}
			}
			value = key + "=" + strings.Join(parts, sep)
			libSet = true
		}
		env = append(env, value)
	}
	if !libSet {
		env = append(env, key+"="+prefix)
	}
	// CUDA enumerates GPUs fastest-first by default; PCI_BUS_ID makes CUDAn match nvidia-smi's index order,
	// which the instance plan (one engine per GPU, device index = nvidia-smi index) relies on.
	// ROCm: rocm-smi card order is assumed to match HIP device order (there is no reliable env equivalent).
	return append(env, "CUDA_DEVICE_ORDER=PCI_BUS_ID")
}
