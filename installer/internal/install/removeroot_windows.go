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
// PowerShell process removes the rest shortly after this program ended.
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

// removalLog receives the error if the delayed removal fails, for support.
const removalLog = "ki-basis-uninstall.log"

// removalScript waits for the uninstaller to exit and retries for a while,
// because a virus scanner may briefly lock fresh files. Paths reach the
// script through environment variables, never through the script text.
const removalScript = `$ErrorActionPreference = 'Stop'
for ($attempt = 1; $attempt -le 30; $attempt++) {
	Start-Sleep -Seconds 1
	try {
		if (Test-Path -LiteralPath $env:KIB_REMOVE) { Remove-Item -LiteralPath $env:KIB_REMOVE -Recurse -Force }
		exit 0
	} catch {
		$last = $_
	}
}
"$(Get-Date -Format o) $env:KIB_REMOVE could not be removed: $last" | Out-File -LiteralPath $env:KIB_LOG -Append
exit 1`

func scheduleRemoval(dir string) error {
	powershell, err := systemPowerShell()
	if err != nil {
		return err
	}
	cmd := exec.Command(powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", removalScript)
	cmd.Env = append(os.Environ(), "KIB_REMOVE="+dir, "KIB_LOG="+filepath.Join(os.TempDir(), removalLog))
	cmd.Dir = os.TempDir() // not inside dir, which must become deletable
	// CREATE_NO_WINDOW gives PowerShell the hidden console it needs to start;
	// a new process group keeps it alive when the uninstaller's console closes.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
