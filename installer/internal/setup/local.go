package setup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/core"
	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/poll"
)

// This file sets KI-Basis up for the chosen role:
//
//   - RoleAllInOne ("everything on this computer"): a Zentrale and an agent
//     enrolled with it, both kept running by the launcher;
//   - RoleAgent: only the agent interface, where the user connects this
//     computer to a Zentrale elsewhere or sets up servers over SSH.

// Timeouts for steps that wait for another process.
const (
	stopTimeout     = time.Minute
	startTimeout    = 90 * time.Second // first start creates certificates and database
	enrollTimeout   = 2 * time.Minute  // agent-bootstrap checks the setup first
	connectTimeout  = 2 * time.Minute  // until the agent's first heartbeat
	pollInterval    = 500 * time.Millisecond
	temporaryGrace  = 15 * time.Second
	preferredUIPort = 3000 // the core's defaults; other ports if these are taken
	preferredAPI    = 8443
)

// localConfig returns the existing launcher configuration, so that a
// reinstallation keeps its Zentrale, ports and enrolled agent, or a new one.
// The data directories are the core's defaults.
func localConfig(dataDir string) (launcher.Config, error) {
	c, err := launcher.LoadConfig(dataDir)
	if err != nil && !errors.Is(err, launcher.ErrNotConfigured) {
		return launcher.Config{}, err
	}
	if err != nil {
		c = launcher.Config{Role: launcher.RoleAllInOne, Agent: core.Agent{Dir: filepath.Join(dataDir, "agent")}}
	}
	if c.Central.Dir == "" {
		c.Central.Dir = filepath.Join(dataDir, "Zentrale")
	}
	return c, nil
}

// planLocal decides the configuration for the chosen role and refuses role
// changes that would leave the agent connected to a Zentrale that no
// longer runs, or to one this installation cannot reach. It changes
// nothing, so it runs first.
func (s *Installation) planLocal() error {
	config, err := localConfig(s.Target.DataDir)
	if err != nil {
		return err
	}
	previous := config
	config.Role = s.role
	s.local = config
	if !config.Agent.Enrolled() {
		return nil
	}
	enrollment, err := config.Agent.Enrollment()
	if err != nil {
		return err
	}
	ownCentral := previous.Central.GatewayPort != 0 && enrollment.Gateway == previous.Central.GatewayURL()
	switch {
	case s.role == launcher.RoleAgent && ownCentral:
		return errors.New("dieser Rechner ist mit seiner eigenen Zentrale verbunden, die in dieser Rolle nicht mehr laufen würde. " +
			"Bitte „Alles auf diesem Rechner“ beibehalten, oder KI-Basis deinstallieren und dabei die Daten löschen")
	case s.role == launcher.RoleAllInOne && !ownCentral:
		return fmt.Errorf("dieser Rechner ist bereits mit einer anderen Zentrale verbunden (%s). "+
			"Bitte die Rolle „Mit einer Zentrale verbinden“ wählen, oder KI-Basis deinstallieren und dabei die Daten löschen", enrollment.Gateway)
	}
	return nil
}

// stopRunning ends a running KI-Basis before its files are replaced; Windows
// cannot replace files of running programs.
func (s *Installation) stopRunning(ctx context.Context) (string, error) {
	_, err := launcher.GetStatus(ctx, s.Target.DataDir)
	running := err == nil
	s.wasRunning = running
	ctx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	if err := stopLocal(ctx, s.Target.DataDir); err != nil {
		return "", err
	}
	if running {
		return "beendet", nil
	}
	return "lief nicht", nil
}

// stopLocal stops the supervisor and an agent started outside of it, for
// example by agent-bootstrap, and waits until the agent has ended.
func stopLocal(ctx context.Context, dataDir string) error {
	if err := launcher.Stop(ctx, dataDir); err != nil {
		return err
	}
	config, err := localConfig(dataDir)
	if err != nil {
		return err
	}
	if err := config.Agent.StopUI(ctx); err != nil {
		return err
	}
	return poll.Until(ctx, stopTimeout, pollInterval, "Agent beenden", func(ctx context.Context) (bool, error) {
		running, err := config.Agent.UIRunning(ctx)
		return !running, err
	})
}

// startLocal hands Zentrale and agent over to the launcher and waits until
// the Zentrale reports the agent as connected: only then does "everything
// on this computer" work.
func (s *Installation) startLocal(ctx context.Context) (string, error) {
	s.stopTemporaryCentral()
	if err := launcher.SaveConfig(s.Target.DataDir, s.local); err != nil {
		return "", err
	}
	if err := install.EnableAutostart(s.Target); err != nil {
		return "", err
	}
	launcherProgram := filepath.Join(s.Target.ProgramDir, bundle.LauncherProgram(s.Target.Platform))
	if err := launcher.EnsureRunning(ctx, s.Target.DataDir, launcherProgram); err != nil {
		return "", err
	}
	if _, err := launcher.WaitForInterface(ctx, s.local); err != nil {
		return "", err
	}
	if s.role == launcher.RoleAgent {
		return "KI-Basis läuft", nil
	}
	enrollment, err := s.local.Agent.Enrollment()
	if err != nil {
		return "", err
	}
	nodeID := enrollment.NodeID
	err = poll.Until(ctx, connectTimeout, time.Second, "Agent verbinden", func(ctx context.Context) (bool, error) {
		return s.admin.NodeConnected(ctx, nodeID)
	})
	if err != nil {
		return "", err
	}
	return "Zentrale und Agent „" + nodeID + "“ laufen", nil
}

func (s *Installation) stopTemporaryCentral() {
	if s.temporaryCentral != nil {
		s.temporaryCentral.Stop(temporaryGrace)
		s.temporaryCentral = nil
	}
}

func (s *Installation) coreProgram() string {
	return filepath.Join(s.Target.ProgramDir, bundle.CoreProgram(s.Target.Platform))
}
