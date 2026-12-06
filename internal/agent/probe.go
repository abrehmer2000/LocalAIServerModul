package agent

// HostResources reports observations, not proof that an accelerator can execute
// this model. Callers should probe the runtime and require an actual answer too.
func HostResources(existingDirectory string) (gpu string, vram, free uint64) {
	h := detectHardware()
	gpu, vram = h.GPU, h.VRAMBytes
	free, _ = freeSpace(existingDirectory)
	return
}

// FreeSpace returns the bytes available to unprivileged writers on the volume holding path.
func FreeSpace(path string) (uint64, error) { return freeSpace(path) }
