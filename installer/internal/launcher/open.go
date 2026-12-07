package launcher

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"localaiserver/installer/internal/browser"
	"localaiserver/installer/internal/poll"
	"localaiserver/installer/internal/proc"
)

// startTimeout bounds how long Open waits for the Zentrale; its first start
// creates certificates and the database.
const startTimeout = 90 * time.Second

// Open makes sure the supervisor runs and opens KI-Basis in the browser,
// signed in: the Zentrale, or the agent interface for RoleAgent. launcher is
// this program, started again in background mode.
func Open(ctx context.Context, dataDir, launcher string) error {
	config, err := LoadConfig(dataDir)
	if err != nil {
		return err
	}
	if err := EnsureRunning(ctx, dataDir, launcher); err != nil {
		return err
	}
	url, err := WaitForInterface(ctx, config)
	if err != nil {
		return err
	}
	return browser.Open(url)
}

// WaitForInterface waits until the configuration's browser interface
// answers and returns the signed-in address to open.
func WaitForInterface(ctx context.Context, config Config) (string, error) {
	if config.Role == RoleAgent {
		if err := poll.Until(ctx, startTimeout, 500*time.Millisecond, "Agent", config.Agent.UIRunning); err != nil {
			return "", err
		}
		return config.Agent.UILink()
	}
	if err := poll.Until(ctx, startTimeout, 500*time.Millisecond, "Zentrale", config.Central.UIAnswers); err != nil {
		return "", err
	}
	return config.Central.LoginURL()
}

// EnsureRunning starts the supervisor in the background unless it runs.
func EnsureRunning(ctx context.Context, dataDir, launcher string) error {
	_, err := GetStatus(ctx, dataDir)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrNotRunning) {
		return err
	}
	return proc.StartDetached(exec.Command(launcher, "--background"))
}
