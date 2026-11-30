package install

import (
	"os/exec"
	"path/filepath"
	"syscall"

	"localaiserver/installer/internal/bundle"
)

// Launch starts the installed KI-Basis. Its own session keeps it running
// when the installer's terminal window is closed.
func Launch(l Layout) error {
	cmd := exec.Command(filepath.Join(l.ProgramDir, bundle.CoreProgram(l.Platform)))
	cmd.Dir = l.ProgramDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
