package install

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"localaiserver/installer/internal/platform"
)

var dirs = UserDirs{
	Home:         "/home/ada",
	Config:       "/home/ada/.config",
	Cache:        "/home/ada/.cache",
	LocalAppData: `C:\Users\ada\AppData\Local`,
	StartMenu:    `C:\Users\ada\Start Menu\Programs`,
	Desktop:      `C:\Users\ada\Desktop`,
}

func TestLayoutForEachSystem(t *testing.T) {
	mac := LayoutFor(platform.DarwinARM64, dirs)
	if mac.ProgramDir != filepath.Join(mac.Root, "Contents", "MacOS") || !strings.HasSuffix(mac.Root, "KI-Basis.app") {
		t.Errorf("macOS layout %+v", mac)
	}
	linux := LayoutFor(platform.LinuxAMD64, dirs)
	if linux.ProgramDir != filepath.Join("/home/ada", ".local", "share", "KI-Basis") || linux.EntryDir == "" {
		t.Errorf("Linux layout %+v", linux)
	}
	win := LayoutFor(platform.WindowsAMD64, dirs)
	if win.EntryDir != dirs.StartMenu || win.DesktopDir != dirs.Desktop || !strings.Contains(win.Root, "Programs") {
		t.Errorf("Windows layout %+v", win)
	}
	for _, l := range []Layout{mac, linux, win} {
		if l.DataDir != filepath.Join(dirs.Config, "KI-Basis") {
			t.Errorf("%s: data dir %s must match the core's os.UserConfigDir()/KI-Basis", l.Platform, l.DataDir)
		}
	}
}

// The bootstrap scripts choose the cache directory before Go runs; the
// uninstaller must find the same one.
func TestCacheDirMatchesBootstrapScripts(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("..", "..", "bootstrap", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	unix, windows := read("bootstrap-unix.sh"), read("bootstrap-windows.ps1")
	checks := map[string]string{
		"$HOME/Library/Caches/KI-Basis/installer":            unix, // os.UserCacheDir on macOS
		"${XDG_CACHE_HOME:-$HOME/.cache}/KI-Basis/installer": unix, // os.UserCacheDir on Linux
		`Join-Path $env:LOCALAPPDATA 'KI-Basis\installer'`:   windows,
	}
	for fragment, script := range checks {
		if !strings.Contains(script, fragment) {
			t.Errorf("bootstrap script no longer contains %q", fragment)
		}
	}
	if got := LayoutFor(platform.WindowsAMD64, dirs).CacheDir; got != filepath.Join(dirs.LocalAppData, "KI-Basis", "installer") {
		t.Errorf("Windows cache dir %s", got)
	}
}

// testLayout is a layout for this computer below a temporary directory.
func testLayout(t *testing.T) Layout {
	base := t.TempDir()
	l := LayoutFor(platform.Host(), UserDirs{
		Home: base, Config: filepath.Join(base, "config"), Cache: filepath.Join(base, "cache"),
		LocalAppData: filepath.Join(base, "local"), StartMenu: filepath.Join(base, "start"), Desktop: filepath.Join(base, "desktop"),
	})
	return l
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func installerBinary(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "installer")
	writeTree(t, filepath.Dir(path), map[string]string{"installer": "installer"})
	return path
}

func TestPlaceInstallsAndReplacesCompletely(t *testing.T) {
	l := testLayout(t)
	first := t.TempDir()
	writeTree(t, first, map[string]string{"ki-basis": "v1", "old-only": "x", "runtime/llama-server": "engine"})
	if err := Place(l, first, installerBinary(t)); err != nil {
		t.Fatal(err)
	}
	second := t.TempDir()
	writeTree(t, second, map[string]string{"ki-basis": "v2", "runtime/llama-server": "engine"})
	if err := Place(l, second, installerBinary(t)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(l.ProgramDir, "ki-basis")); string(data) != "v2" {
		t.Fatalf("core is %q, want v2", data)
	}
	for _, gone := range []string{filepath.Join(l.ProgramDir, "old-only"), l.Root + ".new"} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s survived the replacement", gone)
		}
	}
	if _, err := os.Stat(l.Root + ".previous"); err != nil {
		t.Errorf("replaced installation not kept for a rollback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(l.ProgramDir, InstallerProgram(l.Platform))); err != nil {
		t.Errorf("installer not copied for uninstalling: %v", err)
	}
	if l.Platform.OS == "darwin" {
		if _, err := os.Stat(filepath.Join(l.Root, "Contents", "Info.plist")); err != nil {
			t.Errorf("bundle without Info.plist: %v", err)
		}
	}
}

func TestFailedPlaceKeepsThePreviousInstallation(t *testing.T) {
	l := testLayout(t)
	staging := t.TempDir()
	writeTree(t, staging, map[string]string{"ki-basis": "v1"})
	if err := Place(l, staging, installerBinary(t)); err != nil {
		t.Fatal(err)
	}
	if err := Place(l, staging, filepath.Join(t.TempDir(), "missing-installer")); err == nil {
		t.Fatal("Place succeeded without installer binary")
	}
	if data, _ := os.ReadFile(filepath.Join(l.ProgramDir, "ki-basis")); string(data) != "v1" {
		t.Fatalf("previous installation damaged: %q", data)
	}
	if _, err := os.Stat(l.Root + ".new"); !os.IsNotExist(err) {
		t.Error("half-assembled installation left behind")
	}
}

func TestPlaceCopiesLibraryLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("engine builds for Windows contain no links")
	}
	l := testLayout(t)
	staging := t.TempDir()
	writeTree(t, staging, map[string]string{"runtime/libllama.so.1": "lib"})
	if err := os.Symlink("libllama.so.1", filepath.Join(staging, "runtime", "libllama.so")); err != nil {
		t.Fatal(err)
	}
	if err := Place(l, staging, installerBinary(t)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(l.ProgramDir, "runtime", "libllama.so")); err != nil || string(data) != "lib" {
		t.Fatalf("link not copied: %q, %v", data, err)
	}
}

func TestRecordRoundTripAndSchemaCheck(t *testing.T) {
	l := testLayout(t)
	if err := os.MkdirAll(l.ProgramDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if Installed(l) {
		t.Fatal("Installed before any record exists")
	}
	want := Record{InstalledAt: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), Engine: Engine{Release: "b12858", Variant: "linux-x64-cpu"}}
	if err := WriteRecord(l, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRecord(l)
	if err != nil || !got.InstalledAt.Equal(want.InstalledAt) || got.Engine != want.Engine || !Installed(l) {
		t.Fatalf("read %+v, %v", got, err)
	}
	if err := os.WriteFile(l.RecordPath(), []byte(`{"schema": 99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRecord(l); err == nil {
		t.Fatal("unknown schema accepted")
	}
}

func TestRemoveProgramsDataAndCache(t *testing.T) {
	l := testLayout(t)
	writeTree(t, l.ProgramDir, map[string]string{"ki-basis": "x"})
	writeTree(t, l.Root+".previous", map[string]string{"ki-basis": "old"})
	writeTree(t, l.DataDir, map[string]string{"agent/agent.json": "{}"})
	writeTree(t, l.CacheDir, map[string]string{"bin/ki-basis-installer": "x", "toolchains/go/bin/go": "x", "staging/ki-basis": "x"})

	if err := CleanCache(l); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(l.CacheDir); len(entries) != 1 || entries[0].Name() != "bin" {
		t.Fatalf("cache after cleaning: %v", entries)
	}
	if err := RemovePrograms(l); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{l.Root, l.Root + ".previous"} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s still exists", gone)
		}
	}
	if _, err := os.Stat(l.DataDir); err != nil {
		t.Error("removing programs touched the data")
	}
	if err := errors.Join(RemoveData(l), RemoveCache(l)); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{l.DataDir, l.CacheDir, filepath.Dir(l.CacheDir)} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s still exists", gone)
		}
	}
}

func TestRemoveCacheKeepsForeignFilesInParent(t *testing.T) {
	l := testLayout(t)
	writeTree(t, l.CacheDir, map[string]string{"bin/x": "x"})
	other := filepath.Join(filepath.Dir(l.CacheDir), "other-tool")
	writeTree(t, other, map[string]string{"file": "x"})
	if err := RemoveCache(l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated cache content removed: %v", err)
	}
}
