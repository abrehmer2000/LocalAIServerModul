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

	"localaiserver/installer/internal/core"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/poll"
	"localaiserver/installer/internal/proc"
)

// The steps that only RoleAllInOne needs: a Zentrale on this computer and
// the enrollment of this computer's agent with it.

// setUpCentral starts the Zentrale temporarily, so that the agent can be
// enrolled with it. The launcher takes over in startLocal.
func (s *Installation) setUpCentral(ctx context.Context) (string, error) {
	if err := s.planLocal(); err != nil {
		return "", err
	}
	if s.role == launcher.RoleAgent {
		return "", skip("nur bei „Alles auf diesem Rechner“")
	}
	config := s.local
	var err error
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
	if s.role == launcher.RoleAgent {
		return "", skip("die Verbindungsdatei wählst du gleich in KI-Basis")
	}
	agent := s.local.Agent
	if agent.Enrolled() {
		return "bereits angemeldet", nil // planLocal checked it is this Zentrale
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
