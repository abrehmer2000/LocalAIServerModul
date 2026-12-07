package launcher

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"localaiserver/installer/internal/proc"
)

// ErrAlreadyRunning means another supervisor holds the lock.
var ErrAlreadyRunning = errors.New("KI-Basis is already running")

// Restart timing after a crash: the delay doubles up to maxBackoff and is
// reset once a process has run for stableAfter.
const (
	minBackoff  = time.Second
	maxBackoff  = time.Minute
	stableAfter = 2 * time.Minute
	stopGrace   = 15 * time.Second // time for a graceful shutdown before killing
	maxLogBytes = 1 << 20
)

// ServiceStatus is what the control interface reports about one process.
type ServiceStatus struct {
	Name     string `json:"name"`
	State    string `json:"state"` // "running", "restarting" or "stopped"
	Restarts int    `json:"restarts"`
}

// Supervisor runs the processes of one configuration.
type Supervisor struct {
	Program string // the core executable
	DataDir string
	Config  Config
	Log     *slog.Logger

	mu     sync.Mutex
	status []ServiceStatus
}

type service struct {
	name string
	args []string
}

// services lists what runs for the configuration. With the Zentrale on this
// computer the agent runs once it has an identity (the installer enrolls
// it). On its own, the agent always runs: its interface is where the user
// chooses the connection file.
func (s *Supervisor) services() []service {
	agent := service{name: "agent", args: s.Config.Agent.Args()}
	if s.Config.Role == RoleAgent {
		return []service{agent}
	}
	list := []service{{name: "zentrale", args: s.Config.Central.Args()}}
	if s.Config.Agent.Enrolled() {
		list = append(list, agent)
	}
	return list
}

// Run keeps the services running until ctx ends, a stop is requested through
// the control interface, or every service ended in an orderly way.
func (s *Supervisor) Run(ctx context.Context) error {
	release, err := lock(filepath.Join(s.DataDir, "launcher.lock"))
	if err != nil {
		return err
	}
	defer release()
	if err := proc.ConfineChildren(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	control, err := startControl(s.DataDir, s.snapshot, cancel)
	if err != nil {
		return err
	}
	defer control.close()

	services := s.services()
	s.mu.Lock()
	s.status = make([]ServiceStatus, len(services))
	for i, svc := range services {
		s.status[i] = ServiceStatus{Name: svc.name, State: "running"}
	}
	s.mu.Unlock()

	var wg sync.WaitGroup
	for i, svc := range services {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.keep(ctx, i, svc)
		}()
	}
	wg.Wait()
	return nil
}

// keep runs one service and restarts it after crashes.
func (s *Supervisor) keep(ctx context.Context, index int, svc service) {
	backoff := minBackoff
	for {
		started := time.Now()
		err := s.runOnce(ctx, svc)
		if ctx.Err() != nil || err == nil {
			s.setState(index, "stopped", false)
			if err == nil && ctx.Err() == nil {
				s.Log.Info("service ended", "service", svc.name)
			}
			return
		}
		if time.Since(started) > stableAfter {
			backoff = minBackoff
		}
		s.Log.Warn("service crashed, restarting", "service", svc.name, "error", err, "delay", backoff)
		s.setState(index, "restarting", true)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			s.setState(index, "stopped", false)
			return
		}
		backoff = min(backoff*2, maxBackoff)
		s.setState(index, "running", false)
	}
}

// runOnce runs the service until it exits or ctx ends. Standard output is
// discarded on purpose: quickstart prints the administrator key there.
func (s *Supervisor) runOnce(ctx context.Context, svc service) error {
	logFile, err := LogFile(s.DataDir, svc.name)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd := exec.Command(s.Program, svc.args...)
	cmd.Dir = filepath.Dir(s.Program)
	cmd.Stderr = logFile
	p, err := proc.Start(cmd)
	if err != nil {
		return err
	}
	select {
	case <-p.Exited():
		return p.Err()
	case <-ctx.Done():
		p.Stop(stopGrace)
		return ctx.Err()
	}
}

func (s *Supervisor) setState(index int, state string, restarted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status[index].State = state
	if restarted {
		s.status[index].Restarts++
	}
}

func (s *Supervisor) snapshot() []ServiceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ServiceStatus(nil), s.status...)
}

// LogFile opens <dataDir>/logs/<name>.log for appending, readable by the
// user only. A file that has grown beyond maxLogBytes starts afresh, so that
// logs stay bounded without extra machinery.
func LogFile(dataDir, name string) (*os.File, error) {
	path := filepath.Join(dataDir, "logs", name+".log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > maxLogBytes {
		flags |= os.O_TRUNC
	}
	return os.OpenFile(path, flags, 0o600)
}

// OpenLog returns a logger writing to the supervisor's own log file.
func OpenLog(dataDir string) (*slog.Logger, io.Closer, error) {
	f, err := LogFile(dataDir, "launcher")
	if err != nil {
		return nil, nil, err
	}
	return slog.New(slog.NewTextHandler(f, nil)), f, nil
}
