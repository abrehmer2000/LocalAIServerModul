// Package launcher keeps KI-Basis running in the background and opens it.
//
// The background mode (Supervisor) starts the Zentrale and the local agent,
// restarts them after a crash and stops them on request. Exactly one
// supervisor runs per user, guarded by a file lock; a small loopback control
// interface reports its state and lets the uninstaller stop it. Open starts
// the supervisor if needed and opens the Zentrale in the browser, already
// logged in.
package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"localaiserver/installer/internal/core"
)

// Role says what runs on this computer.
type Role string

const (
	// RoleAllInOne runs Zentrale and agent on this computer.
	RoleAllInOne Role = "all-in-one"
	// RoleAgent runs only the agent interface: it connects this computer to
	// a Zentrale elsewhere and sets up other servers over SSH (the core's
	// "Manager"). The user chooses the connection file there.
	RoleAgent Role = "agent"
)

// configSchema is raised whenever Config changes incompatibly.
const configSchema = 1

// Config is written by the installer and read by the launcher.
type Config struct {
	Schema  int          `json:"schema"`
	Role    Role         `json:"role"`
	Central core.Central `json:"central,omitzero"` // RoleAllInOne only
	Agent   core.Agent   `json:"agent"`
}

// configPath keeps the configuration with the user's data, so that it
// survives reinstallation together with the Zentrale it describes.
func configPath(dataDir string) string { return filepath.Join(dataDir, "launcher.json") }

// ErrNotConfigured means no installation wrote a configuration yet.
var ErrNotConfigured = errors.New("KI-Basis is not set up on this computer")

// LoadConfig reads the configuration from dataDir.
func LoadConfig(dataDir string) (Config, error) {
	raw, err := os.ReadFile(configPath(dataDir))
	if os.IsNotExist(err) {
		return Config{}, ErrNotConfigured
	}
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("launcher.json: %w", err)
	}
	if c.Schema != configSchema {
		return Config{}, fmt.Errorf("launcher.json: unsupported schema %d", c.Schema)
	}
	switch {
	case c.Role != RoleAllInOne && c.Role != RoleAgent:
		return Config{}, fmt.Errorf("launcher.json: unknown role %q", c.Role)
	case c.Agent.Dir == "", c.Role == RoleAllInOne && c.Central.Dir == "":
		return Config{}, errors.New("launcher.json: data directory missing")
	}
	return c, nil
}

// SaveConfig writes c to dataDir, readable by the user only.
func SaveConfig(dataDir string, c Config) error {
	c.Schema = configSchema
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	tmp := configPath(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, configPath(dataDir))
}
