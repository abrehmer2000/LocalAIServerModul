package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// packagedAgent reports whether dir belongs to the packaged agent unit, which polkit lets user ki-basis enable.
func packagedAgent(dir string) bool {
	if filepath.Clean(dir) != "/var/lib/ki-basis/agent" {
		return false
	}
	_, err := os.Stat("/lib/systemd/system/ki-basis-agent.service")
	return err == nil
}

// Install only a per-user service (or enable the packaged unit); no root privileges.
func configureAutostart(executable, dir string, enabled bool) error {
	if packagedAgent(dir) {
		verb := "disable"
		if enabled {
			verb = "enable"
		}
		if err := exec.Command("systemctl", verb, "ki-basis-agent.service").Run(); err != nil {
			return fmt.Errorf("system_service_unavailable")
		}
		return nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(base, "systemd", "user")
	if err = os.MkdirAll(unitDir, 0700); err != nil {
		return err
	}
	path := filepath.Join(unitDir, "ki-basis-agent.service")
	quote := func(s string) string {
		s = strings.ReplaceAll(s, "\n", "\\n")
		s = strings.ReplaceAll(s, "\r", "\\r")
		s = strings.ReplaceAll(s, "%", "%%")
		s = strings.ReplaceAll(s, "\\", "\\\\")
		s = strings.ReplaceAll(s, "\"", "\\\"")
		return "\"" + s + "\""
	}
	if enabled {
		unit := fmt.Sprintf("[Unit]\nDescription=KI-Basis Agent\nAfter=network-online.target\n[Service]\n"+
			"ExecStart=%s agent-ui --open-browser=false --dir %s\nRestart=on-failure\nRestartSec=5\n[Install]\nWantedBy=default.target\n",
			quote(executable), quote(dir))
		if err = os.WriteFile(path, []byte(unit), 0600); err != nil {
			return err
		}
		if err = exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
			return fmt.Errorf("user_service_unavailable")
		}
		if err = exec.Command("systemctl", "--user", "enable", "ki-basis-agent.service").Run(); err != nil {
			return fmt.Errorf("user_service_unavailable")
		}
	} else {
		_ = exec.Command("systemctl", "--user", "disable", "ki-basis-agent.service").Run()
		if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	}
	return nil
}
