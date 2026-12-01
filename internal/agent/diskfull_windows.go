//go:build windows

package agent

import (
	"errors"
	"syscall"
)

// isDiskFull reports whether err means the volume is full (ERROR_HANDLE_DISK_FULL, ERROR_DISK_FULL).
func isDiskFull(err error) bool {
	return errors.Is(err, syscall.Errno(39)) || errors.Is(err, syscall.Errno(112)) || errors.Is(err, syscall.ENOSPC)
}
