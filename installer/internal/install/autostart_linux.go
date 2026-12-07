package install

import (
	"os"
	"path/filepath"

	"localaiserver/installer/internal/bundle"
)

// autostartEntry follows the XDG Autostart specification, which every
// common Linux desktop implements: it starts the launcher's background mode
// at login.
const autostartEntry = "ki-basis.desktop"

// EnableAutostart starts KI-Basis in the background at every login.
func EnableAutostart(l Layout) error {
	exec, err := desktopExec(filepath.Join(l.ProgramDir, bundle.LauncherProgram(l.Platform)), "--background")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(l.AutostartDir, 0o755); err != nil {
		return err
	}
	content := "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=KI-Basis\n" +
		"Comment=KI-Basis im Hintergrund starten\n" +
		"Exec=" + exec + "\n" +
		"Terminal=false\n" +
		"NoDisplay=true\n" +
		"X-GNOME-Autostart-enabled=true\n"
	return os.WriteFile(filepath.Join(l.AutostartDir, autostartEntry), []byte(content), 0o644)
}

// DisableAutostart removes the login item; a missing one is fine.
func DisableAutostart(l Layout) error {
	if err := os.Remove(filepath.Join(l.AutostartDir, autostartEntry)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
