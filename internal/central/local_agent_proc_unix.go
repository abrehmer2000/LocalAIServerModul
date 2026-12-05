//go:build !windows

package central

import "syscall"

func detachedProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func sysProcDetached(a *syscall.SysProcAttr) bool { return a.Setsid }
