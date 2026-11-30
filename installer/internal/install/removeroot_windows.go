package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// removeRoot deletes the installation directory. Windows cannot delete a
// running program, and the uninstaller started from "Installed apps" runs
// from this very directory. Everything else is deleted now; a hidden
// PowerShell process removes the rest a few seconds after this program ended.
func removeRoot(root string) error {
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Dir(exe), filepath.Clean(root)) {
		return os.RemoveAll(root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(root, e.Name())
		if strings.EqualFold(path, exe) {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return scheduleRemoval(root)
}

// removalScript waits for the uninstaller to exit; the directory reaches the
// script through an environment variable, never through the script text.
const removalScript = `Start-Sleep -Seconds 5; Remove-Item -LiteralPath $env:KIB_REMOVE -Recurse -Force`

func scheduleRemoval(dir string) error {
	powershell, err := systemPowerShell()
	if err != nil {
		return err
	}
	cmd := exec.Command(powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", removalScript)
	cmd.Env = append(os.Environ(), "KIB_REMOVE="+dir)
	cmd.Dir = os.TempDir() // not inside dir, which must become deletable
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
