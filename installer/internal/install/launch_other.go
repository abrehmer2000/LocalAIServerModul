//go:build !darwin

package install

import (
	"os/exec"
	"path/filepath"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/proc"
)

// Launch starts the installed launcher, which opens KI-Basis in the browser.
// It is detached, so closing the installer's window does not end it.
func Launch(l Layout) error {
	cmd := exec.Command(filepath.Join(l.ProgramDir, bundle.LauncherProgram(l.Platform)))
	cmd.Dir = l.ProgramDir
	return proc.StartDetached(cmd)
}
