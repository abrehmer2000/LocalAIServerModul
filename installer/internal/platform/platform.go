// Package platform names the operating system and processor combinations the
// installer supports, using Go's own GOOS/GOARCH vocabulary.
package platform

import (
	"fmt"
	"runtime"
	"slices"
)

// Platform is an operating system and processor architecture pair.
type Platform struct {
	OS   string
	Arch string
}

var (
	DarwinAMD64  = Platform{OS: "darwin", Arch: "amd64"}
	DarwinARM64  = Platform{OS: "darwin", Arch: "arm64"}
	LinuxAMD64   = Platform{OS: "linux", Arch: "amd64"}
	LinuxARM64   = Platform{OS: "linux", Arch: "arm64"}
	WindowsAMD64 = Platform{OS: "windows", Arch: "amd64"}
	WindowsARM64 = Platform{OS: "windows", Arch: "arm64"}
)

// Supported lists every platform the installer can run on, in a stable order.
// It is the single source of truth for the toolchain lock file as well.
func Supported() []Platform {
	return []Platform{DarwinAMD64, DarwinARM64, LinuxAMD64, LinuxARM64, WindowsAMD64, WindowsARM64}
}

// Host returns the platform the current process was built for.
func Host() Platform {
	return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
}

// Parse reads the "os-arch" form produced by String.
func Parse(s string) (Platform, error) {
	for _, p := range Supported() {
		if p.String() == s {
			return p, nil
		}
	}
	return Platform{}, fmt.Errorf("unsupported platform %q", s)
}

// IsSupported reports whether p is one of Supported.
func (p Platform) IsSupported() bool {
	return slices.Contains(Supported(), p)
}

// String returns the "os-arch" form, e.g. "darwin-arm64".
func (p Platform) String() string {
	return p.OS + "-" + p.Arch
}

// Executable returns the file name of a program called name on p.
func (p Platform) Executable(name string) string {
	if p.OS == "windows" {
		return name + ".exe"
	}
	return name
}
