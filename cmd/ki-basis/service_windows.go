//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// serviceStopWait bounds how long a stop request waits for the request drain.
const serviceStopWait = 60 * time.Second

// localServiceSID is NT AUTHORITY\LocalService, the least-privileged built-in account that can listen and write the data directory.
const localServiceSID = "*S-1-5-19"

func serviceName(role string) string {
	if role == roleAgent {
		return "KI-Basis-Agent"
	}
	return "KI-Basis-Zentrale"
}

// runService runs under the service control manager, or in the console when started by hand.
func runService(o serviceOptions) error {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		return runInConsole(o)
	}
	closeLog := openServiceLog(o.dir)
	defer closeLog()
	return svc.Run(serviceName(o.role), &windowsService{opts: o})
}

// openServiceLog sends slog to service.log in the data directory because a service has no console.
func openServiceLog(dir string) func() {
	if os.MkdirAll(dir, 0700) != nil {
		return func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, "service.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return func() {}
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(f, nil)))
	return func() { _ = f.Close() }
}

type windowsService struct{ opts serviceOptions }

// Execute implements svc.Handler: it starts the role, then cancels it gracefully on stop or shutdown.
func (w *windowsService) Execute(args []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	if shouldSkipServiceStart(args, w.opts) {
		return false, 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runForeground(ctx, w.opts) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: uint32(serviceStopWait / time.Millisecond)}
				cancel()
				select {
				case <-done:
				case <-time.After(serviceStopWait):
				}
				return false, 0
			}
		case err := <-done:
			if err != nil {
				slog.Error("service stopped", "error", err)
				return true, 1
			}
			return false, 0
		}
	}
}

// installService registers the service with the SCM, restricts the data directory and starts it unless --no-start is set.
func installService(o serviceOptions) error {
	if err := prepareInstall(o); err != nil {
		return err
	}
	if err := restrictDir(o.dir); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	name := serviceName(o.role)
	if existing, openErr := m.OpenService(name); openErr == nil {
		defer existing.Close()
		// An older install may still be on manual start; the start type is only ever set here, as SYSTEM.
		if cfg, cerr := existing.Config(); cerr == nil && cfg.StartType != mgr.StartAutomatic {
			cfg.StartType, cfg.DelayedAutoStart = mgr.StartAutomatic, true
			_ = existing.UpdateConfig(cfg)
		}
		return startService(m, name, o.noStart)
	}
	args := []string{"service", "run", o.role, "--dir", o.dir, "--port", strconv.Itoa(o.uiPort), "--api-port", strconv.Itoa(o.apiPort)}
	s, err := m.CreateService(name, executable, mgr.Config{
		DisplayName:      "KI-Basis " + o.role,
		Description:      "KI-Basis " + o.role + " (local AI gateway)",
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
		ServiceStartName: `NT AUTHORITY\LocalService`,
	}, args...)
	if err != nil {
		return err
	}
	defer s.Close()
	_ = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 3600)
	return startService(m, name, o.noStart)
}

func startService(m *mgr.Mgr, name string, noStart bool) error {
	if noStart {
		return nil
	}
	s, err := m.OpenService(name)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.Start(onDemandStartArg); err != nil {
		return fmt.Errorf("start service: %w", err)
	}
	return nil
}

// uninstallService stops and deletes the service; data stays.
func uninstallService(o serviceOptions) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName(o.role))
	if err != nil {
		return nil
	}
	defer s.Close()
	if status, qerr := s.Control(svc.Stop); qerr == nil {
		for deadline := time.Now().Add(serviceStopWait); status.State != svc.Stopped && time.Now().Before(deadline); {
			time.Sleep(500 * time.Millisecond)
			if status, err = s.Query(); err != nil {
				break
			}
		}
	}
	if err = s.Delete(); err != nil {
		return errors.Join(errors.New("delete service"), err)
	}
	return nil
}

// restrictDir limits the data directory to SYSTEM, Administrators and LocalService, so private keys stay
// away from ordinary users; administrators (who run the installer) can still read the admin access file.
func restrictDir(dir string) error {
	out, err := exec.Command("icacls", dir, "/inheritance:r", "/grant:r",
		"*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", localServiceSID+":(OI)(CI)M").CombinedOutput()
	if err != nil {
		return fmt.Errorf("icacls: %w: %s", err, out)
	}
	return nil
}
