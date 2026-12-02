package runtimes

import "errors"

// ErrUnsupported means no pinned runtime matches the platform.
var ErrUnsupported = errors.New("runtime_unsupported")

// Select picks the pinned build for a platform from the embedded allowlist.
func Select(goos, goarch, backend, gpuVendor string) (Entry, error) {
	l, err := Default()
	if err != nil {
		return Entry{}, err
	}
	return l.Select(goos, goarch, backend, gpuVendor)
}

// Select picks the best entry. backend is the detected hardware backend (cpu, cuda, rocm, vulkan, metal) and gpuVendor
// one of nvidia, amd, intel, apple or "" (unknown); either one signals a GPU.
func (l Allowlist) Select(goos, goarch, backend, gpuVendor string) (Entry, error) {
	for _, want := range preference(goos, goarch, backend, gpuVendor) {
		for _, e := range l.Entries {
			if e.OS == goos && e.Arch == goarch && e.Backend == want {
				return e, nil
			}
		}
	}
	return Entry{}, ErrUnsupported
}

// preference lists acceptable backends, best first. Official Linux CUDA/ROCm builds are not assumed, so Linux GPUs use Vulkan.
func preference(goos, goarch, backend, vendor string) []string {
	gpu := (backend != "" && backend != "cpu") || vendor != ""
	nvidia := vendor == "nvidia" || backend == "cuda"
	amd := vendor == "amd" || backend == "rocm"
	switch {
	case goos == "darwin" && goarch == "arm64":
		return []string{"metal", "cpu"}
	case goos == "windows" && nvidia:
		return []string{"cuda", "vulkan", "cpu"}
	case goos == "windows" && amd:
		return []string{"hip", "vulkan", "cpu"}
	case gpu && (goos == "windows" || goos == "linux"):
		return []string{"vulkan", "cpu"}
	}
	return []string{"cpu"}
}
