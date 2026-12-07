package install

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows/registry"

	"localaiserver/installer/internal/bundle"
)

const (
	// runKey lists programs Windows starts at the user's login.
	runKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue = "KI-Basis"
)

// EnableAutostart starts KI-Basis in the background at every login.
func EnableAutostart(l Layout) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	launcher := filepath.Join(l.ProgramDir, bundle.LauncherProgram(l.Platform))
	return key.SetStringValue(runValue, `"`+launcher+`" --background`)
}

// DisableAutostart removes the login entry; a missing one is fine.
func DisableAutostart(Layout) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.DeleteValue(runValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
