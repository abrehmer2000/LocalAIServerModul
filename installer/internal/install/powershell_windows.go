package install

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// systemPowerShell returns the absolute path of Windows PowerShell, so that a
// powershell.exe in PATH or the working directory is never started instead.
func systemPowerShell() (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), nil
}
