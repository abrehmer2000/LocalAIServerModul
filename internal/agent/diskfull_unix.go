//go:build !windows

package agent

import (
	"errors"
	"syscall"
)

// isDiskFull reports whether err means the volume or the user's quota is exhausted.
func isDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
