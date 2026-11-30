// Package proc starts and stops the KI-Basis processes the installer and the
// launcher run in the background: without console windows, as a group that
// includes the processes they start themselves (such as llama-server), and
// detached from the terminal or console that started them.
package proc

import (
	"os/exec"
	"time"
)

// Process is a started child together with its own child processes.
type Process struct {
	cmd    *exec.Cmd
	exited chan struct{}
	err    error
}

// Start runs cmd as a new process group without a visible window.
func Start(cmd *exec.Cmd) (*Process, error) {
	configureGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{cmd: cmd, exited: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// Exited is closed when the process has ended.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// Err is the process's result once Exited is closed: nil for exit code 0.
func (p *Process) Err() error { return p.err }

// Stop ends the process group: politely first where the system allows it
// (SIGTERM on Unix), forcibly after grace. It returns once the process ended.
func (p *Process) Stop(grace time.Duration) {
	select {
	case <-p.exited:
		cleanUpGroup(p.cmd)
		return
	default:
	}
	if askToStop(p.cmd) {
		select {
		case <-p.exited:
			cleanUpGroup(p.cmd)
			return
		case <-time.After(grace):
		}
	}
	killGroup(p.cmd)
	<-p.exited
}

// StartDetached starts cmd so that it outlives the caller and the caller's
// terminal or console, e.g. the launcher's background mode.
func StartDetached(cmd *exec.Cmd) error {
	configureDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
