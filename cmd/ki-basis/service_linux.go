package main

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

func unitPath(role string) string { return "/etc/systemd/system/ki-basis-" + role + ".service" }

// runService runs in the foreground; systemd supervises the process and journald collects stderr.
func runService(o serviceOptions) error { return runInConsole(o) }

// installService writes the unit for role and starts it unless --no-start is set.
func installService(o serviceOptions) error {
	if !serverServiceAvailable() {
		return errors.New("systemd and root are required")
	}
	if err := ensureServiceUser(); err != nil {
		return err
	}
	if err := prepareInstall(o); err != nil {
		return err
	}
	if err := chownTree(o.dir); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if err = writeUnit(o, executable); err != nil {
		return err
	}
	if err = writeGPUGroupDropIn(o.role, existingGroups(gpuGroups)); err != nil {
		return err
	}
	name := "ki-basis-" + o.role + ".service"
	if !serviceCommand("daemon-reload") || !serviceCommand("enable", name) {
		return errors.New("systemctl enable failed")
	}
	if o.noStart || serviceCommand("start", name) {
		return nil
	}
	return errors.New("systemctl start failed")
}

// writeUnit never replaces a unit this program did not write; an existing agent unit keeps its user, so an upgrade
// never produces a second unit or flips a root-owned data directory to another owner.
func writeUnit(o serviceOptions, executable string) error {
	path := unitPath(o.role)
	existing, err := os.ReadFile(path)
	switch {
	case err == nil && !strings.HasPrefix(string(existing), unitMarker):
		return errors.New("foreign_unit_present")
	case err == nil && o.role == roleAgent:
		return nil
	case err != nil && !os.IsNotExist(err):
		return err
	}
	unit := zentraleUnit(executable, o.dir)
	if o.role == roleAgent {
		unit = agentUnit(executable, o.dir, o.uiPort, true)
	}
	return writePrivate(path, []byte(unit))
}

// uninstallService stops and removes the unit; data stays.
func uninstallService(o serviceOptions) error {
	name := "ki-basis-" + o.role + ".service"
	_ = serviceCommand("disable", "--now", name)
	if err := os.Remove(unitPath(o.role)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = serviceCommand("daemon-reload")
	return nil
}

// ensureServiceUser creates the dedicated system account when the package scripts did not.
func ensureServiceUser() error {
	if _, err := user.Lookup(serviceUser); err == nil {
		return nil
	}
	return exec.Command("useradd", "--system", "--user-group", "--home-dir", "/var/lib/ki-basis", "--shell", "/usr/sbin/nologin",
		serviceUser).Run()
}

// chownTree hands a freshly created or migrated data directory to the service user.
func chownTree(dir string) error {
	u, err := user.Lookup(serviceUser)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, uid, gid)
	})
}

// gpuGroups are the device groups an engine may need; a group missing on the host must not stop the unit.
var gpuGroups = []string{"video", "render"}

func existingGroups(names []string) []string {
	var found []string
	for _, name := range names {
		if _, err := user.LookupGroup(name); err == nil {
			found = append(found, name)
		}
	}
	return found
}

func removeDropIn(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// writeGPUGroupDropIn lists only groups that exist, or removes the drop-in when none does.
func writeGPUGroupDropIn(role string, groups []string) error {
	if role != roleAgent {
		return nil
	}
	dir := unitPath(role) + ".d"
	path := filepath.Join(dir, "10-gpu-groups.conf")
	if len(groups) == 0 {
		return removeDropIn(path)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return writePrivate(path, []byte("[Service]\nSupplementaryGroups="+strings.Join(groups, " ")+"\n"))
}
