package install

import (
	"os"
	"path/filepath"
	"strings"
)

// On macOS the application bundle in ~/Applications is the entry; Launchpad
// and Spotlight list it. A second, minimal bundle "KI-Basis deinstallieren"
// starts the uninstaller, which also stops the background processes and
// removes the login item: moving the app to the Trash would leave both.

const uninstallBundleInfo = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key><string>uninstall</string>
	<key>CFBundleIdentifier</key><string>de.ki-basis.uninstall</string>
	<key>CFBundleName</key><string>KI-Basis deinstallieren</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>LSUIElement</key><true/>
</dict>
</plist>
`

func uninstallBundle(l Layout) string {
	return filepath.Join(filepath.Dir(l.Root), "KI-Basis deinstallieren.app")
}

// CreateEntries adds the uninstall application next to KI-Basis.
func CreateEntries(l Layout) error {
	contents := filepath.Join(uninstallBundle(l), "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(uninstallBundleInfo), 0o644); err != nil {
		return err
	}
	script := "#!/bin/sh\nexec " + shellQuote(filepath.Join(l.ProgramDir, InstallerProgram(l.Platform))) + " -uninstall\n"
	return os.WriteFile(filepath.Join(contents, "MacOS", "uninstall"), []byte(script), 0o755)
}

// RemoveEntries deletes the uninstall application; a missing one is fine.
func RemoveEntries(l Layout) error {
	return os.RemoveAll(uninstallBundle(l))
}

// shellQuote wraps s in single quotes, which the shell takes literally;
// a single quote inside is written as '\”.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
