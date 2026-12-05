package main

import (
	"io/fs"
	"os"
)

// vulkanProbe inspects the host through fsys (rooted at "/") so tests can supply a fake file system.
type vulkanProbe struct {
	fsys fs.FS
}

func vulkanLoaderDirs() []string {
	return []string{
		"usr/lib", "usr/lib64", "lib", "lib64",
		"usr/lib/x86_64-linux-gnu", "usr/lib/aarch64-linux-gnu", "lib/x86_64-linux-gnu", "lib/aarch64-linux-gnu",
	}
}

func vulkanICDDirs() []string {
	return []string{"usr/share/vulkan/icd.d", "etc/vulkan/icd.d", "usr/local/share/vulkan/icd.d"}
}

func (p vulkanProbe) anyIn(dirs []string, name string) bool {
	for _, d := range dirs {
		if _, err := fs.Stat(p.fsys, d+"/"+name); err == nil {
			return true
		}
	}
	return false
}

// check reports the first missing Vulkan building block for an NVIDIA GPU; state is "ok" or "warning".
func (p vulkanProbe) check() (state, message string) {
	if !p.anyIn(vulkanLoaderDirs(), "libvulkan.so.1") {
		return "warning", "Vulkan-Loader fehlt (libvulkan.so.1). Linux-NVIDIA läuft über Vulkan. " +
			"Installieren: Debian/Ubuntu `libvulkan1`, Fedora `vulkan-loader`. Bis dahin läuft das Modell auf der CPU."
	}
	if !p.anyIn(vulkanICDDirs(), "nvidia_icd.json") {
		return "warning", "NVIDIA-Vulkan-Treiber fehlt (nvidia_icd.json). Den proprietären NVIDIA-Treiber samt Vulkan-Teil " +
			"installieren (Ubuntu `libnvidia-gl-<Version>`, Fedora `xorg-x11-drv-nvidia`). Bis dahin läuft das Modell auf der CPU."
	}
	return "ok", "Vulkan-Loader und NVIDIA-Treiber gefunden. Die Beschleunigung wird erst beim Modellstart bestätigt."
}

// checkVulkan adds the Vulkan finding on Linux when an NVIDIA GPU was detected; other systems need no loader.
func (o *setupInspection) checkVulkan(goos string, p vulkanProbe) {
	if goos != "linux" {
		return
	}
	state, msg := p.check()
	o.add("vulkan", state, msg)
}

func hostVulkanProbe() vulkanProbe { return vulkanProbe{fsys: os.DirFS("/")} }
