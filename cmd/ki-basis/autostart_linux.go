package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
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
	if enabled {
		unit := fmt.Sprintf("[Unit]\nDescription=KI-Basis Agent\nAfter=network-online.target\n[Service]\n"+
			"ExecStart=%s agent-ui --open-browser=false --dir %s\nRestart=on-failure\nRestartSec=5\n[Install]\nWantedBy=default.target\n",
			systemdQuote(executable), systemdQuote(dir))
		if err = os.WriteFile(path, []byte(unit), 0600); err != nil {
			return err
		}
		if err = exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
			return fmt.Errorf("user_service_unavailable")
		}
		if err = exec.Command("systemctl", "--user", "enable", "ki-basis-agent.service").Run(); err != nil {
			return fmt.Errorf("user_service_unavailable")
		}
		// without linger the user unit starts only at login, which is no autostart after a reboot
		if err = enableLinger(runCommand, currentUserName()); err != nil {
			_ = exec.Command("systemctl", "--user", "disable", "ki-basis-agent.service").Run() // keep display and state equal
			return err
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

func runCommand(name string, args ...string) error { return exec.Command(name, args...).Run() }

func currentUserName() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

// enableLinger keeps the user's services running without a login session.
func enableLinger(run func(string, ...string) error, userName string) error {
	if userName == "" || run("loginctl", "enable-linger", userName) != nil {
		return errors.New("linger_unavailable")
	}
	return nil
}
