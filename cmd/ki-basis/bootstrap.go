package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
)

type bootstrapOptions struct {
	dir               string
	bundlePath        string
	runtimePath       string
	installExecutable string
	resume            bool
	service           bool
}

// bootstrapRun carries the state shared between the bootstrap steps.
type bootstrapRun struct {
	bootstrapOptions
	identityPath string
	existing     bool
	bundle       control.Bundle
	settings     agentSettings
	exe          string
}

func parseBootstrapFlags(args []string) (bootstrapOptions, error) {
	flags := flag.NewFlagSet("agent-bootstrap", flag.ContinueOnError)
	var o bootstrapOptions
	flags.StringVar(&o.dir, "dir", "", "private agent directory")
	flags.StringVar(&o.bundlePath, "bundle", "", "one-time connection file")
	flags.StringVar(&o.runtimePath, "runtime", "", "optional runtime archive")
	flags.StringVar(&o.installExecutable, "install-executable", "", "install the transferred executable under the bootstrap lock")
	flags.BoolVar(&o.resume, "resume", false, "resume the matching enrolled identity without replacing credentials")
	flags.BoolVar(&o.service, "service", false, "install a systemd service when supported and running as root")
	return o, flags.Parse(args)
}

func bootstrapAgent(args []string) error {
	opts, e := parseBootstrapFlags(args)
	if e != nil {
		return e
	}
	absolute, e := filepath.Abs(opts.dir)
	if e != nil || opts.dir == "" {
		return errors.New("agent_directory_required")
	}
	opts.dir = absolute
	if e = os.MkdirAll(absolute, 0700); e != nil {
		return e
	}
	unlock, e := lockBootstrap(absolute)
	if e != nil {
		return e
	}
	defer unlock()
	run := &bootstrapRun{bootstrapOptions: opts, identityPath: filepath.Join(absolute, "agent.json")}
	if e = run.prepare(); e != nil {
		return e
	}
	if run.existing {
		if running, e := run.validateBootstrapIdentity(); e != nil || running {
			return e
		}
	}
	return run.enrollAndLaunch()
}

func readBootstrapBundle(path string) (control.Bundle, error) {
	var bundle control.Bundle
	raw, e := os.ReadFile(path)
	if e != nil || len(raw) > 65536 || json.Unmarshal(raw, &bundle) != nil {
		return bundle, errors.New("invalid_connection_file")
	}
	return bundle, nil
}

// prepare checks the identity state and loads the connection file and the service decision.
func (r *bootstrapRun) prepare() error {
	_, identityErr := os.Stat(r.identityPath)
	r.existing = identityErr == nil
	if identityErr != nil && !os.IsNotExist(identityErr) {
		return errors.New("agent_identity_unreadable")
	}
	if r.resume && !r.existing {
		return errors.New("agent_identity_missing")
	}
	if r.existing && !r.resume {
		return errors.New("agent_identity_already_exists")
	}
	var e error
	if r.bundle, e = readBootstrapBundle(r.bundlePath); e != nil {
		return e
	}
	if mode := readRestartMode(r.dir); r.existing && (mode == "systemd" || mode == "systemd_pending") {
		r.service = true
	}
	if r.service && !serverServiceAvailable() {
		return errors.New("agent_service_unavailable_or_failed")
	}
	return nil
}

// validateBootstrapIdentity refuses a foreign identity and reports an already running agent.
func (r *bootstrapRun) validateBootstrapIdentity() (running bool, err error) {
	state, err := agent.Load(r.identityPath)
	if err != nil || state.Identity.Node.ID != r.bundle.NodeID || state.Gateway != r.bundle.Gateway ||
		strings.TrimSpace(state.Identity.CA) != strings.TrimSpace(r.bundle.CA) {
		return false, errors.New("agent_identity_mismatch")
	}
	if _, running = reuseSetupSession(r.dir); running {
		result := map[string]any{"connected": true, "node_id": r.bundle.NodeID, "already_running": true, "restart_mode": "existing"}
		return true, json.NewEncoder(os.Stdout).Encode(result)
	}
	return false, nil
}

func (r *bootstrapRun) loadBootstrapSettings() error {
	r.settings = agentSettings{Models: filepath.Join(r.dir, "models")}
	if !r.existing {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, "settings.json"))
	if err != nil || json.Unmarshal(raw, &r.settings) != nil {
		return errors.New("agent_settings_invalid")
	}
	return nil
}

// moveExecutable installs the transferred binary next to the agent directory, never over an identity.
func (r *bootstrapRun) moveExecutable() error {
	destination, err := filepath.Abs(r.installExecutable)
	if err != nil || r.existing || filepath.Dir(destination) != filepath.Dir(r.dir) || filepath.Base(destination) != "ki-basis" {
		return errors.New("agent_install_destination_invalid")
	}
	if err = os.Rename(r.exe, destination); err != nil {
		return err
	}
	r.exe = destination
	return nil
}

// locateRuntime finds or extracts the engine binary; the returned cleanup drops an unused extraction.
func (r *bootstrapRun) locateRuntime() (cleanup func(), err error) {
	candidates := []string{
		filepath.Join(filepath.Dir(r.exe), "runtime", "llama-server"),
		filepath.Join(filepath.Dir(r.exe), "runtime", "llama-server.exe"), // Windows file name, as in agent-ui
		"/workspace/llama-runtime/llama-server",
		"/workspace/llama.cpp/build/bin/llama-server",
	}
	for _, p := range candidates {
		if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() {
			r.settings.Binary = p
			break
		}
	}
	if r.settings.Binary == "" {
		r.settings.Binary, _ = exec.LookPath("llama-server")
	}
	if r.runtimePath == "" {
		return func() {}, nil
	}
	if _, e := os.Stat(r.runtimePath); e != nil {
		if os.IsNotExist(e) {
			return func() {}, nil
		}
		return nil, e
	}
	stage, e := os.MkdirTemp(r.dir, "runtime-")
	if e != nil {
		return nil, e
	}
	cleanup = func() {
		if _, err := os.Stat(r.identityPath); os.IsNotExist(err) {
			os.RemoveAll(stage)
		}
	}
	if r.settings.Binary, e = extractRuntime(r.runtimePath, stage); e != nil {
		os.RemoveAll(stage)
		return nil, e
	}
	return cleanup, nil
}

// pickEnginePort returns the first free loopback engine address, or "" when none is free.
func pickEnginePort() string {
	for port := 8082; port < 8182; port++ {
		l, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if e == nil {
			l.Close()
			return fmt.Sprintf("http://127.0.0.1:%d", port)
		}
	}
	return ""
}

func (r *bootstrapRun) enrollAndLaunch() error {
	if e := r.loadBootstrapSettings(); e != nil {
		return e
	}
	var e error
	if r.exe, e = os.Executable(); e != nil {
		return e
	}
	if r.installExecutable != "" {
		if e = r.moveExecutable(); e != nil {
			return e
		}
	}
	if !r.existing {
		cleanup, e := r.locateRuntime()
		if e != nil {
			return e
		}
		defer cleanup()
		if engine := pickEnginePort(); engine != "" {
			r.settings.Engine = engine
		}
	}
	if e = r.connectAndPersist(); e != nil {
		return e
	}
	port, e := freeLoopbackPort()
	if e != nil {
		return e
	}
	if r.service {
		return r.launchService(port)
	}
	return r.launchBackground(port)
}

// connectAndPersist runs the setup checks, stores the settings and enrolls a new identity.
func (r *bootstrapRun) connectAndPersist() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	inspectionBundle := r.bundle
	if r.existing {
		inspectionBundle.Expires = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	}
	if report := inspectSetup(ctx, r.settings, &inspectionBundle, false); !report.Ready {
		return &bootstrapFailure{Code: "setup_checks_failed", Checks: report.Checks}
	}
	ca := filepath.Join(r.dir, "join-ca.crt")
	if e := os.WriteFile(ca, []byte(r.bundle.CA), 0600); e != nil {
		return e
	}
	defer os.Remove(ca)
	data, _ := json.Marshal(r.settings)
	if e := writePrivate(filepath.Join(r.dir, "settings.json"), data); e != nil {
		return e
	}
	if !r.existing {
		if agent.Join(ctx, r.bundle.Gateway, r.bundle.Token, ca, r.identityPath) != nil {
			return errors.New("agent_enrollment_failed")
		}
	}
	// The enrollment token must not outlive a successful join.
	_ = os.Remove(r.bundlePath)
	if r.runtimePath != "" {
		_ = os.Remove(r.runtimePath)
	}
	return nil
}

func freeLoopbackPort() (int, error) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return 0, e
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (r *bootstrapRun) launchService(port int) error {
	if e := writeRestartMode(r.dir, "systemd_pending"); e != nil {
		return e
	}
	if !installServerService(r.exe, r.dir, port) {
		return errors.New("agent_service_unavailable_or_failed")
	}
	if !waitSetupSession(r.dir) {
		return errors.New("agent_service_start_failed")
	}
	if e := writeRestartMode(r.dir, "systemd"); e != nil {
		return e
	}
	result := map[string]any{
		"connected": true, "node_id": r.bundle.NodeID, "setup_port": port,
		"data_directory": r.dir, "service": true, "restart_mode": "systemd",
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func (r *bootstrapRun) launchBackground(port int) error {
	log, e := os.OpenFile(filepath.Join(r.dir, "setup.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer log.Close()
	cmd := exec.Command(r.exe, "agent-ui", "--dir", r.dir, "--port", fmt.Sprint(port), "--open-browser=false", "--quiet-setup")
	cmd.Stdout = log
	cmd.Stderr = log
	detachBootstrap(cmd)
	if e = cmd.Start(); e != nil {
		return e
	}
	if !waitSetupSession(r.dir) {
		stopBootstrap(cmd)
		return errors.New("agent_background_start_failed")
	}
	if e = writeRestartMode(r.dir, "manual"); e != nil {
		stopBootstrap(cmd)
		return e
	}
	pid := cmd.Process.Pid
	cmd.Process.Release()
	result := map[string]any{
		"connected": true, "node_id": r.bundle.NodeID, "pid": pid, "setup_port": port,
		"data_directory": r.dir, "service": false, "restart_mode": "manual",
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

// Only structured setup diagnostics cross SSH; never raw subprocess stderr.
type bootstrapFailure struct {
	Code   string       `json:"error"`
	Checks []setupCheck `json:"checks,omitempty"`
}

func (e *bootstrapFailure) Error() string { return e.Code }
func waitSetupSession(dir string) bool {
	for i := 0; i < 40; i++ {
		if _, ok := reuseSetupSession(dir); ok {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// Host-specific launch metadata is deliberately excluded from portable backups.
func writeRestartMode(dir, mode string) error {
	raw, _ := json.Marshal(map[string]string{"mode": mode})
	return writePrivate(filepath.Join(dir, "deployment.json"), raw)
}
func readRestartMode(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, "deployment.json"))
	var info struct {
		Mode string `json:"mode"`
	}
	if err != nil || json.Unmarshal(raw, &info) != nil {
		return "unknown"
	}
	switch info.Mode {
	case "manual", "systemd", "systemd_pending":
		return info.Mode
	}
	return "unknown"
}

func lockBootstrap(dir string) (func(), error) {
	release, err := lockProcessFile(dir, ".bootstrap.lock")
	if err != nil {
		if err.Error() == "agent_process_in_use" {
			return nil, errors.New("agent_setup_in_progress")
		}
		return nil, errors.New("agent_storage_unavailable")
	}
	return release, nil
}
