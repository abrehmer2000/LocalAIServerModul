//go:build !windows

package agent

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

func detectRAM() uint64 {
	switch runtime.GOOS {
	case "linux":
		if b, err := os.ReadFile("/proc/meminfo"); err == nil {
			return parseMeminfo(string(b))
		}
	case "darwin":
		v, _ := strconv.ParseUint(strings.TrimSpace(runTool("sysctl", "-n", "hw.memsize")), 10, 64)
		return v
	}
	return 0
}
