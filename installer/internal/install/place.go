package install

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrInUse means the existing installation could not be replaced or removed,
// typically because KI-Basis is still running (Windows locks running files).
var ErrInUse = errors.New("KI-Basis is still running")

// Place installs the staged programs and the running installer (which later
// uninstalls them). The new installation is assembled next to the old one
// and swapped in only when complete, so a failure leaves the previous
// installation untouched. A replaced installation is kept until
// CommitPrograms or brought back by RestorePrograms.
func Place(l Layout, staging, installer string) error {
	next := l.Root + ".new"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	if err := assembleRoot(l, next, staging, installer); err != nil {
		os.RemoveAll(next)
		return err
	}
	return swap(next, l.Root)
}

func assembleRoot(l Layout, root, staging, installer string) error {
	programDir := root
	if l.Platform.OS == "darwin" {
		programDir = filepath.Join(root, "Contents", "MacOS")
		if err := writeBundleInfo(root); err != nil {
			return err
		}
	}
	if err := copyTree(staging, programDir); err != nil {
		return err
	}
	return copyFile(installer, filepath.Join(programDir, InstallerProgram(l.Platform)), 0o755)
}

// swap replaces root with next. The old installation is kept as
// root+".previous", and restored if the swap itself fails.
func swap(next, root string) error {
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return err
	}
	previous := root + ".previous"
	if err := os.RemoveAll(previous); err != nil {
		return err
	}
	hadPrevious := false
	if _, err := os.Stat(root); err == nil {
		if err := os.Rename(root, previous); err != nil {
			os.RemoveAll(next)
			return fmt.Errorf("%w: %v", ErrInUse, err)
		}
		hadPrevious = true
	}
	if err := os.Rename(next, root); err != nil {
		if hadPrevious {
			os.Rename(previous, root)
		}
		return err
	}
	return nil
}

// CommitPrograms discards the replaced installation once the new one has
// proven to work.
func CommitPrograms(l Layout) error {
	return os.RemoveAll(l.Root + ".previous")
}

// ErrNoPrevious means there is no replaced installation to go back to.
var ErrNoPrevious = errors.New("no previous installation kept")

// RestorePrograms brings back the installation Place replaced.
func RestorePrograms(l Layout) error {
	previous := l.Root + ".previous"
	if _, err := os.Stat(previous); os.IsNotExist(err) {
		return ErrNoPrevious
	}
	if err := removeRoot(l.Root); err != nil {
		return fmt.Errorf("%w: %v", ErrInUse, err)
	}
	return os.Rename(previous, l.Root)
}

// copyTree copies files, directories and links from src into dst.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch mode := d.Type(); {
		case mode.IsDir():
			return os.MkdirAll(target, 0o755)
		case mode&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case mode.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			return copyFile(path, target, info.Mode().Perm())
		default:
			return fmt.Errorf("%s: unsupported file type %s", path, mode)
		}
	})
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

// bundleInfo makes ~/Applications/KI-Basis.app a regular macOS application
// that starts the launcher. LSUIElement keeps a Dock icon from bouncing:
// KI-Basis runs in the background and opens its interface in the browser.
const bundleInfo = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key><string>ki-basis-launcher</string>
	<key>CFBundleIdentifier</key><string>de.ki-basis.app</string>
	<key>CFBundleName</key><string>KI-Basis</string>
	<key>CFBundleDisplayName</key><string>KI-Basis</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>LSMinimumSystemVersion</key><string>11.0</string>
	<key>LSUIElement</key><true/>
	<key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
`

func writeBundleInfo(root string) error {
	contents := filepath.Join(root, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(bundleInfo), 0o644)
}
