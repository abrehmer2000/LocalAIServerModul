// Package source locates and validates the KI-Basis source tree the user
// downloaded, so that every later step can rely on its shape.
package source

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// CoreModule is the module path of the KI-Basis core in the root go.mod.
	CoreModule = "localaiserver"
	// CorePackage is the main package of the ki-basis program, relative to Root.
	CorePackage = "./cmd/ki-basis"
)

// ErrNotSourceTree means the directory is not a complete KI-Basis download.
var ErrNotSourceTree = errors.New("not a complete KI-Basis source tree")

// Layout is a validated KI-Basis source tree.
type Layout struct {
	// Root is the absolute path of the directory holding the core go.mod.
	Root string
}

// Locate validates root and returns its layout.
func Locate(root string) (Layout, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return Layout{}, err
	}
	module, err := modulePath(filepath.Join(absolute, "go.mod"))
	if err != nil {
		return Layout{}, fmt.Errorf("%w: %v", ErrNotSourceTree, err)
	}
	if module != CoreModule {
		return Layout{}, fmt.Errorf("%w: %s declares module %q, want %q", ErrNotSourceTree, absolute, module, CoreModule)
	}
	l := Layout{Root: absolute}
	for _, dir := range []string{filepath.Join(absolute, filepath.FromSlash(CorePackage)), l.InstallerDir()} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return Layout{}, fmt.Errorf("%w: missing directory %s", ErrNotSourceTree, dir)
		}
	}
	return l, nil
}

// InstallerDir is the directory of the installer module.
func (l Layout) InstallerDir() string {
	return filepath.Join(l.Root, "installer")
}

// modulePath returns the module directive of a go.mod file.
func modulePath(goMod string) (string, error) {
	f, err := os.Open(goMod)
	if err != nil {
		return "", err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%s has no module directive", goMod)
}
