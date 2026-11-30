package install

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"localaiserver/installer/internal/bundle"
)

// Menu entries in ~/.local/share/applications, found by every desktop
// environment that follows the freedesktop.org specifications.
const (
	appEntry       = "ki-basis.desktop"
	uninstallEntry = "ki-basis-uninstall.desktop"
)

// CreateEntries adds KI-Basis and its uninstaller to the application menu.
func CreateEntries(l Layout) error {
	start, err := desktopExec(filepath.Join(l.ProgramDir, bundle.LauncherProgram(l.Platform)))
	if err != nil {
		return err
	}
	uninstall, err := desktopExec(filepath.Join(l.ProgramDir, InstallerProgram(l.Platform)), "-uninstall")
	if err != nil {
		return err
	}
	entries := map[string]string{
		appEntry:       desktopEntry("KI-Basis", "Lokale KI verwalten", start, "Utility;Network;"),
		uninstallEntry: desktopEntry("KI-Basis deinstallieren", "KI-Basis von diesem Rechner entfernen", uninstall, "Settings;"),
	}
	if err := os.MkdirAll(l.EntryDir, 0o755); err != nil {
		return err
	}
	for name, content := range entries {
		if err := os.WriteFile(filepath.Join(l.EntryDir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	refreshMenus(l)
	return nil
}

// RemoveEntries deletes the menu entries; missing ones are fine.
func RemoveEntries(l Layout) error {
	var errs []error
	for _, name := range []string{appEntry, uninstallEntry} {
		if err := os.Remove(filepath.Join(l.EntryDir, name)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	refreshMenus(l)
	return errors.Join(errs...)
}

// refreshMenus asks the menu cache to rescan, where the tool exists. Most
// desktops notice new files on their own; failures are therefore ignored.
func refreshMenus(l Layout) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "update-desktop-database", l.EntryDir).Run()
}
