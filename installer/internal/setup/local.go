package setup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/core"
	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/poll"
	"localaiserver/installer/internal/proc"
)

// This file sets up "everything on this computer": a Zentrale and an agent
// that is enrolled with it, both kept running by the launcher.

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
func localConfig(dataDir string) (launcher.Config, error) {
	c, err := launcher.LoadConfig(dataDir)
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, launcher.ErrNotConfigured) {
		return launcher.Config{}, err
	}
	return launcher.Config{
		Role:    launcher.RoleAllInOne,
		Central: core.Central{Dir: filepath.Join(dataDir, "Zentrale")},
		Agent:   core.Agent{Dir: filepath.Join(dataDir, "agent")},
	}, nil
}

// stopRunning ends a running KI-Basis before its files are replaced; Windows
// cannot replace files of running programs.
func (s *Installation) stopRunning(ctx context.Context) (string, error) {
	_, err := launcher.GetStatus(ctx, s.Target.DataDir)
	running := err == nil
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

// setUpCentral starts the Zentrale temporarily, so that the agent can be
// enrolled with it. The launcher takes over in startLocal.
func (s *Installation) setUpCentral(ctx context.Context) (string, error) {
	config, err := localConfig(s.Target.DataDir)
	if err != nil {
		return "", err
	}
	if config.Central.Initialized() {
		// quickstart ignores --gateway-port once config.json exists.
		if config.Central.GatewayPort, err = config.Central.ConfiguredGatewayPort(); err != nil {
			return "", err
		}
	} else {
		config.Central.GatewayPort = freePort(preferredAPI)
	}
	if config.Central.UIPort == 0 || !portFree(config.Central.UIPort) {
		config.Central.UIPort = freePort(preferredUIPort)
	}
	s.local = config

	logFile, err := launcher.LogFile(s.Target.DataDir, "zentrale")
	if err != nil {
		return "", err
	}
	defer logFile.Close()
	cmd := exec.Command(s.coreProgram(), config.Central.Args()...)
	cmd.Stderr = logFile // stdout is discarded: quickstart prints the administrator key there
	if s.temporaryCentral, err = proc.Start(cmd); err != nil {
		return "", err
	}
	err = poll.Until(ctx, startTimeout, pollInterval, "Zentrale starten", func(ctx context.Context) (bool, error) {
		admin, err := core.NewAdmin(config.Central)
		if err != nil {
			return false, err // files appear during the first start
		}
		s.admin = admin
		return admin.Reachable(ctx) == nil, nil
	})
	if err != nil {
		return "", err
	}
	return "Ports " + strconv.Itoa(config.Central.UIPort) + " und " + strconv.Itoa(config.Central.GatewayPort), nil
}

// enrollAgent registers this computer as a model server of the Zentrale.
// An agent that is enrolled already keeps its identity.
func (s *Installation) enrollAgent(ctx context.Context) (string, error) {
	agent := s.local.Agent
	if agent.Enrolled() {
		return "bereits angemeldet", nil
	}
	hostname, _ := os.Hostname()
	base := core.NodeID(hostname)
	var connection []byte
	var nodeID string
	var err error
	// The Zentrale may know this name from an earlier installation whose
	// agent data was deleted; then a numbered name is used.
	for attempt := 1; attempt <= 9; attempt++ {
		nodeID = base
		if attempt > 1 {
			nodeID = fmt.Sprintf("%s-%d", base, attempt)
		}
		connection, err = s.admin.Enroll(ctx, nodeID)
		if !errors.Is(err, core.ErrNodeExists) {
			break
		}
	}
	if err != nil {
		return "", err
	}
	if err := s.runBootstrap(ctx, agent, connection); err != nil {
		return "", err
	}
	// agent-bootstrap leaves the agent running on its own; the launcher must
	// own it, so stop that instance and wait until it has ended.
	if err := agent.StopUI(ctx); err != nil {
		return "", err
	}
	err = poll.Until(ctx, stopTimeout, pollInterval, "Agent übergeben", func(ctx context.Context) (bool, error) {
		running, err := agent.UIRunning(ctx)
		return !running, err
	})
	return "als „" + nodeID + "“", err
}

// runBootstrap hands the connection file to agent-bootstrap. The file holds
// a one-time token: it is private, never logged, and gone afterwards.
func (s *Installation) runBootstrap(ctx context.Context, agent core.Agent, connection []byte) error {
	file := filepath.Join(s.Target.DataDir, "connection.json")
	if err := os.WriteFile(file, connection, 0o600); err != nil {
		return err
	}
	defer os.Remove(file) // the core deletes it on success; this covers failures
	ctx, cancel := context.WithTimeout(ctx, enrollTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.coreProgram(), agent.BootstrapArgs(file)...)
	// The output is structured diagnostics (checks, node ID); no secrets.
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("agent-bootstrap: %w\n%s", err, out)
	}
	return nil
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
	if err := poll.Until(ctx, startTimeout, pollInterval, "Zentrale starten", s.local.Central.UIAnswers); err != nil {
		return "", err
	}
	nodeID, err := s.local.Agent.NodeID()
	if err != nil {
		return "", err
	}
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

// portFree reports whether a loopback port can be bound right now.
func portFree(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// freePort returns preferred if it is free, else a port the system assigns.
func freePort(preferred int) int {
	if portFree(preferred) {
		return preferred
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return preferred // nothing better is known; starting will report it
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
