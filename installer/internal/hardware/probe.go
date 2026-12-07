// Package hardware measures what matters for running a local model (memory,
// free disk space, graphics hardware) and turns it into advice for the user.
//
// Measuring is best effort: a value that cannot be determined stays zero and
// is reported as unknown. The advice never blocks the installation; the
// computer may still serve as management console for other servers.
package hardware

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"localaiserver/installer/internal/platform"
)

// GiB is the unit used for memory and disk sizes ("GB" in the interface,
// matching how operating systems label RAM).
const GiB = 1 << 30

// GPU is an NVIDIA graphics card reported by nvidia-smi.
type GPU struct {
	Name        string `json:"name"`
	MemoryBytes uint64 `json:"memory_bytes"`
}

// Report holds the measured values; zero means unknown.
type Report struct {
	Platform      platform.Platform `json:"-"`
	MemoryBytes   uint64            `json:"memory_bytes"`
	FreeDiskBytes uint64            `json:"free_disk_bytes"`
	NVIDIA        []GPU             `json:"nvidia,omitempty"`
	// RenderNode reports a Linux GPU with a kernel driver (/dev/dri/renderD*),
	// which the Vulkan build of the engine may be able to use.
	RenderNode bool `json:"render_node"`
}

// AppleSilicon reports a Mac whose GPU the engine uses through Metal.
func (r Report) AppleSilicon() bool {
	return r.Platform == platform.DarwinARM64
}

// probeTimeout bounds external tools such as nvidia-smi.
const probeTimeout = 10 * time.Second

// Probe measures this computer. diskPath is where KI-Basis and its models
// will be stored; it need not exist yet.
func Probe(ctx context.Context, diskPath string) Report {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	r := Report{Platform: platform.Host()}
	r.MemoryBytes, _ = totalMemory()
	if dir, err := existingAncestor(diskPath); err == nil {
		r.FreeDiskBytes, _ = freeDisk(dir)
	}
	r.NVIDIA = nvidiaGPUs(ctx)
	r.RenderNode = hasRenderNode()
	return r
}

// existingAncestor returns path or its closest existing parent directory.
func existingAncestor(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", os.ErrNotExist
		}
		path = parent
	}
}
