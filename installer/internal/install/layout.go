// Package install puts the staged KI-Basis programs in place for the current
// user, creates the operating system's entries (shortcuts, menu entries,
// uninstall registration) and removes all of it again. It never needs
// administrator rights.
package install

import (
	"errors"
	"os"
	"path/filepath"

	"localaiserver/installer/internal/platform"
)

// Layout says where an installation lives on one computer.
type Layout struct {
	Platform platform.Platform
	// Root is replaced as a whole on installation: the program directory,
	// or the application bundle on macOS.
	Root string
	// ProgramDir holds the core, agents/ and runtime/.
	ProgramDir string
	// DataDir holds keys, audit log and models written by the core. It
	// survives uninstallation unless the user asks otherwise.
	DataDir string
	// CacheDir is the installer's work directory, as chosen by the bootstrap
	// scripts; TestCacheDirMatchesBootstrapScripts keeps both in step.
	CacheDir string
	// EntryDir holds the menu entries (Windows: Start menu programs folder,
	// Linux: ~/.local/share/applications). Unused on macOS, where the bundle
	// in ~/Applications is the entry.
	EntryDir string
	// DesktopDir is the user's desktop; Windows only.
	DesktopDir string
	// AutostartDir holds the login item: LaunchAgents on macOS, the XDG
	// autostart folder on Linux. Windows uses the registry instead.
	AutostartDir string
}

// UserDirs are the per-user base directories a Layout is derived from.
type UserDirs struct {
	Home         string
	Config       string // os.UserConfigDir
	Cache        string // os.UserCacheDir (macOS, Linux)
	LocalAppData string // Windows
	StartMenu    string // Windows: FOLDERID_Programs
	Desktop      string // Windows: FOLDERID_Desktop
}

// The installer's name for itself in the program directory.
const installerProgram = "ki-basis-installer"

// InstallerProgram returns the installer's file name on p.
func InstallerProgram(p platform.Platform) string {
	return p.Executable(installerProgram)
}

// LayoutFor derives the layout for p from dirs.
func LayoutFor(p platform.Platform, dirs UserDirs) Layout {
	l := Layout{Platform: p, DataDir: filepath.Join(dirs.Config, "KI-Basis")}
	switch p.OS {
	case "windows":
		l.Root = filepath.Join(dirs.LocalAppData, "Programs", "KI-Basis")
		l.ProgramDir = l.Root
		l.CacheDir = filepath.Join(dirs.LocalAppData, "KI-Basis", "installer")
		l.EntryDir = dirs.StartMenu
		l.DesktopDir = dirs.Desktop
	case "darwin":
		l.Root = filepath.Join(dirs.Home, "Applications", "KI-Basis.app")
		l.ProgramDir = filepath.Join(l.Root, "Contents", "MacOS")
		l.CacheDir = filepath.Join(dirs.Cache, "KI-Basis", "installer")
		l.AutostartDir = filepath.Join(dirs.Home, "Library", "LaunchAgents")
	default:
		l.Root = filepath.Join(dirs.Home, ".local", "share", "KI-Basis")
		l.ProgramDir = l.Root
		l.CacheDir = filepath.Join(dirs.Cache, "KI-Basis", "installer")
		l.EntryDir = filepath.Join(dirs.Home, ".local", "share", "applications")
		l.AutostartDir = filepath.Join(dirs.Config, "autostart")
	}
	return l
}

// CurrentLayout returns the layout for this user on this computer.
func CurrentLayout() (Layout, error) {
	dirs, err := currentUserDirs()
	if err != nil {
		return Layout{}, err
	}
	return LayoutFor(platform.Host(), dirs), nil
}

func commonUserDirs() (UserDirs, error) {
	home, errHome := os.UserHomeDir()
	config, errConfig := os.UserConfigDir()
	cache, errCache := os.UserCacheDir()
	if err := errors.Join(errHome, errConfig, errCache); err != nil {
		return UserDirs{}, err
	}
	return UserDirs{Home: home, Config: config, Cache: cache}, nil
}
