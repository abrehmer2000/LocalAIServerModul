package hardware

import "golang.org/x/sys/unix"

func totalMemory() (uint64, error) {
	return unix.SysctlUint64("hw.memsize")
}

// Macs have no Linux render nodes; Apple Silicon is detected by platform.
func hasRenderNode() bool { return false }
