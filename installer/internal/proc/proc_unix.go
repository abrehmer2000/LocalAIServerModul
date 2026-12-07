//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// configureGroup puts the child in a process group of its own, so that the
// whole group, including the engine it starts, can be signalled at once.
func configureGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// askToStop sends SIGTERM to the group; the core shuts down gracefully on it.
func askToStop(cmd *exec.Cmd) bool {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) == nil
}

func killGroup(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// cleanUpGroup ends processes the child left behind when it exited.
func cleanUpGroup(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// configureDetached starts a new session: no controlling terminal, so
// closing the installer's terminal window does not hang it up.
func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// ConfineChildren is only needed on Windows; on Unix process groups do it.
func ConfineChildren() error { return nil }
