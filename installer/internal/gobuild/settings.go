package gobuild

import (
	"path/filepath"

	"localaiserver/installer/internal/platform"
)

// Settings returns the environment entries that make a build hermetic. They
// are appended after os.Environ, and os/exec uses the last value of a
// duplicated key, so they override whatever the user has configured while
// HOME, PATH, TEMP and HTTPS proxy settings stay intact.
//
// bootstrap/bootstrap-unix.sh and bootstrap/bootstrap-windows.ps1 build the
// installer itself with the same settings; TestBootstrapScriptsUseSameSettings
// keeps them in sync.
func Settings(cacheDir string, target platform.Platform) []string {
	return []string{
		"GOOS=" + target.OS,
		"GOARCH=" + target.Arch,
		"CGO_ENABLED=0",     // pure Go: no C compiler on the user's machine
		"GOTOOLCHAIN=local", // never switch to a toolchain other than the verified one
		"GOENV=off",         // ignore the user's go env file
		"GOWORK=off",
		"GOFLAGS=-trimpath -modcacherw", // no local paths in binaries; deletable module cache
		"GOROOT=",
		"GOPATH=" + filepath.Join(cacheDir, "gopath"),
		"GOMODCACHE=" + filepath.Join(cacheDir, "gomodcache"),
		"GOCACHE=" + filepath.Join(cacheDir, "gocache"),
		// Modules come only from the public proxy and are always checked
		// against the checksum database and go.sum.
		"GOPROXY=https://proxy.golang.org",
		"GOSUMDB=sum.golang.org",
		"GOPRIVATE=",
		"GONOPROXY=",
		"GONOSUMDB=",
		"GOINSECURE=",
		"GOEXPERIMENT=",
		// The toolchain keeps per-user state such as its telemetry setting in
		// the user's configuration folder. Pointing that folder into the
		// cache keeps the user's own folders free of build leftovers; the
		// installer deletes the cache afterwards. The bootstrap scripts turn
		// telemetry off there before the first build.
		"HOME=" + filepath.Join(cacheDir, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(cacheDir, "home", ".config"),
		"APPDATA=" + filepath.Join(cacheDir, "home", "AppData"),
	}
}
