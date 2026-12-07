package install

import (
	"context"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"localaiserver/installer/internal/bundle"
)

// launchAgentLabel identifies the login item to launchd.
const launchAgentLabel = "de.ki-basis.launcher"

// EnableAutostart registers a LaunchAgent that starts the launcher's
// background mode at login. launchd restarts it only after a crash
// (KeepAlive/SuccessfulExit=false), not after an orderly stop.
func EnableAutostart(l Layout) error {
	if err := os.MkdirAll(l.AutostartDir, 0o755); err != nil {
		return err
	}
	plist, err := launchAgent(filepath.Join(l.ProgramDir, bundle.LauncherProgram(l.Platform)))
	if err != nil {
		return err
	}
	return os.WriteFile(launchAgentPath(l), []byte(plist), 0o644)
}

// DisableAutostart unloads and removes the LaunchAgent; a missing one is fine.
func DisableAutostart(l Layout) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Only loaded after a login; failing because it is not loaded is fine.
	_ = exec.CommandContext(ctx, "launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchAgentLabel).Run()
	if err := os.Remove(launchAgentPath(l)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func launchAgentPath(l Layout) string {
	return filepath.Join(l.AutostartDir, launchAgentLabel+".plist")
}

// launchAgent renders the property list; the program path is XML-escaped.
func launchAgent(program string) (string, error) {
	var escaped strings.Builder
	if err := xml.EscapeText(&escaped, []byte(program)); err != nil {
		return "", err
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + launchAgentLabel + `</string>
	<key>ProgramArguments</key>
	<array><string>` + escaped.String() + `</string><string>--background</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
	<key>ProcessType</key><string>Background</string>
</dict>
</plist>
`, nil
}
