package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"time"

	"localaiserver/internal/management"
)

// policy holds the timing knobs of engine supervision and model download. Production uses defaultPolicy;
// tests inject smaller values through the withPolicy constructor option.
type policy struct {
	MaxCrashes  int                       // consecutive crashes after which an engine instance is given up
	Backoff     func(n int) time.Duration // wait before restart number n (1-based)
	StableAfter time.Duration             // a run at least this long resets the crash counter
	WaitDelay   time.Duration             // grace between cancelling and force-closing the child's pipes

	DownloadStall   time.Duration             // abort a download that received no bytes for this long
	DownloadRetries int                       // attempts per model download (stalls and network errors)
	DownloadBackoff func(n int) time.Duration // wait before download retry n (1-based)
}

func defaultPolicy() policy {
	return policy{
		MaxCrashes:      5,
		Backoff:         func(n int) time.Duration { return time.Duration(1<<(n-1)) * time.Second },
		StableAfter:     10 * time.Minute,
		WaitDelay:       3 * time.Second,
		DownloadStall:   2 * time.Minute,
		DownloadRetries: 4,
		DownloadBackoff: func(n int) time.Duration { return time.Duration(5*n) * time.Second },
	}
}

// supervisor runs one engine process and restarts it after crashes. The binary is a local operator
// setting, never supplied by the gateway or a model repository; arguments are fixed, never a shell.
type supervisor struct {
	binary    string
	args      []string
	policy    policy
	log       *slog.Logger
	keys      *keyring // optional: a fresh API key per process start is published here under hostport
	hostport  string
	scanners  *scannerSet          // optional: lets a successful health probe end output matching
	onStart   func()               // the process has been started
	onExit    func()               // the process has ended (also on cancellation)
	onOffload func(gpu, total int) // the engine reported how many model layers it put on the GPU
}

// runOnce starts the engine once and waits for it; code and deterministic classify why it ended.
func (s supervisor) runOnce(ctx context.Context) (code string, deterministic bool, exitErr error) {
	diag := newDiagnostics()
	diag.onOffload = s.onOffload
	s.scanners.set(s.hostport, diag)
	cmd := exec.CommandContext(ctx, s.binary, s.args...)
	cmd.Env = RuntimeEnvironment(s.binary)
	if s.keys != nil {
		// Environment instead of --api-key: the key stays out of the process list.
		key := newEngineKey()
		s.keys.set(s.hostport, key)
		cmd.Env = append(cmd.Env, engineKeyEnv+"="+key)
	}
	cmd.Stdout, cmd.Stderr = diag, diag
	configureProcess(cmd)
	cmd.Cancel = func() error { return killProcessTree(cmd) }
	cmd.WaitDelay = s.policy.WaitDelay
	if exitErr = cmd.Start(); exitErr != nil {
		code, deterministic = management.ErrEngineFailed, false
		if errors.Is(exitErr, os.ErrNotExist) || errors.Is(exitErr, exec.ErrNotFound) {
			code, deterministic = management.ErrEngineMissing, true
		}
	} else {
		if s.onStart != nil {
			s.onStart()
		}
		exitErr = cmd.Wait()
		if s.onExit != nil {
			s.onExit()
		}
		code, deterministic = diag.result()
	}
	return code, deterministic, exitErr
}

// run supervises the process until ctx ends (returns "") or the crash budget is exhausted or the failure is
// deterministic (returns the report error code). Engine output is scanned for diagnostics only; it is never
// stored or forwarded because it can contain customer data. A run that lasted StableAfter resets the budget.
func (s supervisor) run(ctx context.Context) string {
	crashes := 0
	if s.keys != nil {
		defer s.keys.drop(s.hostport)
	}
	for ctx.Err() == nil {
		started := time.Now()
		code, deterministic, exitErr := s.runOnce(ctx)
		if ctx.Err() != nil {
			return ""
		}
		uptime := time.Since(started)
		if uptime >= s.policy.StableAfter && crashes > 0 {
			s.log.Info("engine was stable, crash counter reset", "previous_crashes", crashes, "uptime", uptime.Round(time.Second))
			crashes = 0
		}
		crashes++
		s.log.Warn("engine process exited", "code", code, "crashes", crashes, "uptime", uptime.Round(time.Millisecond), "exit", exitErr)
		if deterministic || crashes >= s.policy.MaxCrashes {
			return code
		}
		t := time.NewTimer(s.policy.Backoff(crashes))
		select {
		case <-ctx.Done():
			t.Stop()
			return ""
		case <-t.C:
		}
	}
	return ""
}
