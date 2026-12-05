//go:build darwin

package main

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
)

// macServiceUser is the hidden account the package postinstall creates; launchd falls back to root without it.
const macServiceUser = "_kibasis"

func plistPath(role string) string { return "/Library/LaunchDaemons/" + launchdLabel(role) + ".plist" }

// runService runs in the foreground; launchd supervises the process and captures its output.
// A not yet connected agent keeps running: it is the setup endpoint "Diesen Rechner verwenden" talks to. Only switched-off
// autostart ends it; exit code 0 keeps KeepAlive(SuccessfulExit=false) from restarting it.
func runService(o serviceOptions) error {
	if o.role == roleAgent && autostartDisabled(o.dir) {
		slog.Info("Autostart ist ausgeschaltet; Agent beendet sich sofort", "flag", filepath.Join(o.dir, autostartOffFile))
		return nil
	}
	return runInConsole(o)
}

// installService writes the launchd plist and bootstraps it unless --no-start is set.
func installService(o serviceOptions) error {
	if os.Geteuid() != 0 {
		return errors.New("root required")
	}
	if err := prepareInstall(o); err != nil {
		return err
	}
	account := ""
	if u, err := user.Lookup(macServiceUser); err == nil {
		account = macServiceUser
		if err = chownTree(o.dir, u); err != nil {
			return err
		}
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if err = os.MkdirAll("/Library/Logs/KI-Basis", 0755); err != nil {
		return err
	}
	if err = writePrivate(plistPath(o.role), []byte(launchdPlist(o.role, executable, o.dir, account))); err != nil {
		return err
	}
	if o.noStart {
		return nil
	}
	return exec.Command("launchctl", "bootstrap", "system", plistPath(o.role)).Run()
}

// uninstallService unloads and removes the daemon; data stays.
func uninstallService(o serviceOptions) error {
	_ = exec.Command("launchctl", "bootout", "system/"+launchdLabel(o.role)).Run()
	if err := os.Remove(plistPath(o.role)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func chownTree(dir string, u *user.User) error {
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, uid, gid)
	})
}
