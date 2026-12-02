package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

func serverServiceAvailable() bool {
	if os.Geteuid() != 0 {
		return false
	}
	info, err := os.Stat("/run/systemd/system")
	if err != nil || !info.IsDir() {
		return false
	}
	_, err = exec.LookPath("systemctl")
	return err == nil
}
func serviceCommand(args ...string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", args...).Run() == nil
}
func installServerService(executable, dir string, port int) bool {
	if !serverServiceAvailable() {
		return false
	}
	path := "/etc/systemd/system/ki-basis-agent.service"
	if raw, e := os.ReadFile(path); e == nil && !strings.HasPrefix(string(raw), unitMarker) {
		return false
	} else if e != nil && !os.IsNotExist(e) {
		return false
	}
	if raw, e := os.ReadFile(path); e == nil && !strings.Contains(string(raw), agentExecPrefix(executable, dir)) {
		return false
	}
	if writePrivate(path, []byte(agentUnit(executable, dir, port, false))) != nil {
		return false
	}
	if !serviceCommand("daemon-reload") {
		return false
	}
	const name = "ki-basis-agent.service"
	return serviceCommand("enable", "--now", name) &&
		serviceCommand("is-enabled", "--quiet", name) &&
		serviceCommand("is-active", "--quiet", name)
}
