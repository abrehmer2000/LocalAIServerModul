package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows/registry"

	"localaiserver/installer/internal/bundle"
)

const (
	shortcutName = "KI-Basis.lnk"
	// uninstallKey makes Windows list KI-Basis under "Installed apps".
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\KI-Basis`
)

// CreateEntries adds Start menu and desktop shortcuts and registers the
// uninstaller with Windows, all for the current user only.
func CreateEntries(l Layout) error {
	target := filepath.Join(l.ProgramDir, bundle.LauncherProgram(l.Platform))
	for _, dir := range []string{l.EntryDir, l.DesktopDir} {
		if err := createShortcut(filepath.Join(dir, shortcutName), target, l.ProgramDir); err != nil {
			return err
		}
	}
	return register(l)
}

// RemoveEntries deletes shortcuts and registration; missing ones are fine.
func RemoveEntries(l Layout) error {
	var errs []error
	for _, dir := range []string{l.EntryDir, l.DesktopDir} {
		if err := os.Remove(filepath.Join(dir, shortcutName)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, uninstallKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// shortcutScript uses the Windows Script Host's COM interface, the standard
// way to write .lnk files without extra libraries. The paths reach the
// script through environment variables, never through the script text.
const shortcutScript = `$ErrorActionPreference = 'Stop'
$link = (New-Object -ComObject WScript.Shell).CreateShortcut($env:KIB_LINK)
$link.TargetPath = $env:KIB_TARGET
$link.WorkingDirectory = $env:KIB_WORKDIR
$link.Description = 'KI-Basis'
$link.Save()`

func createShortcut(link, target, workDir string) error {
	powershell, err := systemPowerShell()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", shortcutScript)
	cmd.Env = append(os.Environ(), "KIB_LINK="+link, "KIB_TARGET="+target, "KIB_WORKDIR="+workDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("creating shortcut %s: %w\n%s", link, err, out)
	}
	return nil
}

func register(l Layout) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	installer := filepath.Join(l.ProgramDir, InstallerProgram(l.Platform))
	texts := map[string]string{
		"DisplayName":     "KI-Basis",
		"Publisher":       "KI-Basis",
		"DisplayIcon":     filepath.Join(l.ProgramDir, bundle.LauncherProgram(l.Platform)),
		"InstallLocation": l.ProgramDir,
		"UninstallString": `"` + installer + `" -uninstall`,
	}
	for name, value := range texts {
		if err := key.SetStringValue(name, value); err != nil {
			return err
		}
	}
	size, err := directorySize(l.ProgramDir)
	if err != nil {
		return err
	}
	dwords := map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": uint32(size >> 10)}
	for name, value := range dwords {
		if err := key.SetDWordValue(name, value); err != nil {
			return err
		}
	}
	return nil
}

// directorySize sums the sizes of the regular files below dir.
func directorySize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	return total, err
}
