package install

import (
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"

	"localaiserver/installer/internal/bundle"
)

// Launch starts the installed KI-Basis detached from the installer's
// console, so that closing that window does not end it.
func Launch(l Layout) error {
	cmd := exec.Command(filepath.Join(l.ProgramDir, bundle.GUIProgram))
	cmd.Dir = l.ProgramDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
