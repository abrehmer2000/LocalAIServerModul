package main

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
)

// autostartOffFile marks an agent whose admin switched autostart off. Windows keeps the service on automatic start
// permanently (nobody but SYSTEM/Administrators may change the start type) and the agent exits at once instead.
const autostartOffFile = "autostart.off"

// autostartDisabled reports whether the autostart flag is set in the data directory.
func autostartDisabled(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, autostartOffFile))
	return err == nil
}

// setAutostartFlag writes or removes the flag; enabling autostart means no flag.
func setAutostartFlag(dir string, enabled bool) error {
	path := filepath.Join(dir, autostartOffFile)
	if enabled {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return os.WriteFile(path, nil, 0600)
}

// agentConnected is what the agent UI itself uses to tell a joined agent from a fresh one: its state file.
func agentConnected(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "agent.json"))
	return err == nil
}

// skipAgentStart is true when the agent service must end cleanly at once (autostart off, or not connected yet);
// exit code 0 keeps the SCM from reporting an error or restarting it. Connecting writes agent.json and starts the service.
func skipAgentStart(o serviceOptions) bool {
	if o.role != roleAgent {
		return false
	}
	switch {
	case autostartDisabled(o.dir):
		slog.Info("Autostart ist ausgeschaltet; Agent beendet sich sofort", "flag", filepath.Join(o.dir, autostartOffFile))
	case !agentConnected(o.dir):
		slog.Info("Agent ist noch nicht verbunden; Dienst beendet sich sofort", "dir", o.dir)
	default:
		return false
	}
	return true
}
