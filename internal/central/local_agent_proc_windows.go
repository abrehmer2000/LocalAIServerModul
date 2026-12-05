//go:build windows

package central

import "syscall"

func detachedProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func sysProcDetached(a *syscall.SysProcAttr) bool {
	return a.CreationFlags&syscall.CREATE_NEW_PROCESS_GROUP != 0
}
