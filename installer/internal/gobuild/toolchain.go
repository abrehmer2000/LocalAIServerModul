// Package gobuild runs the pinned, checksum-verified Go toolchain that the
// bootstrap scripts provide. Every build runs in a hermetic environment: the
// user's own Go settings can change neither what is built nor where source
// code is downloaded from.
package gobuild

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"localaiserver/installer/internal/platform"
)

// maxOutput bounds the compiler output kept for error reports.
const maxOutput = 16 << 10

// Toolchain is a Go installation plus the private caches it builds with.
type Toolchain struct {
	goBinary string
	cacheDir string
}

// Target is one program to build.
type Target struct {
	Dir      string // module directory the package is resolved in
	Package  string // package path relative to Dir, e.g. "./cmd/ki-basis"
	Platform platform.Platform
	Output   string // path of the program to write
	// GUI builds a Windows program without a console window, for programs
	// started from a shortcut. It has no effect on other systems.
	GUI bool
}

// BuildError reports a failed build together with the end of its output.
type BuildError struct {
	Target Target
	Err    error
	Output string
}

func (e *BuildError) Error() string {
	return fmt.Sprintf("go build %s for %s: %v", e.Target.Package, e.Target.Platform, e.Err)
}

func (e *BuildError) Unwrap() error { return e.Err }

// New returns a toolchain for goBinary that keeps all its caches in cacheDir.
func New(goBinary, cacheDir string) (*Toolchain, error) {
	goBinary, err := filepath.Abs(goBinary)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(goBinary); err != nil {
		return nil, fmt.Errorf("go toolchain: %w", err)
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("go toolchain: %s is not a file", goBinary)
	}
	cacheDir, err = filepath.Abs(cacheDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, err
	}
	return &Toolchain{goBinary: goBinary, cacheDir: cacheDir}, nil
}

// Build compiles target. A cancelled context stops the compiler and returns
// the context's error rather than a BuildError.
func (t *Toolchain) Build(ctx context.Context, target Target) error {
	args := []string{"build", "-o", target.Output}
	if target.GUI && target.Platform.OS == "windows" {
		args = append(args, "-ldflags=-H=windowsgui")
	}
	cmd := exec.CommandContext(ctx, t.goBinary, append(args, target.Package)...)
	cmd.Dir = target.Dir
	cmd.Env = append(os.Environ(), Settings(t.cacheDir, target.Platform)...)
	output := newTail(maxOutput)
	// Using one comparable writer for both streams makes os/exec serialise
	// the writes, so tail needs no lock.
	cmd.Stdout, cmd.Stderr = output, output
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return &BuildError{Target: target, Err: err, Output: output.String()}
	}
	return nil
}

// BuildOutput returns the compiler output of a failed build, if err is one.
func BuildOutput(err error) string {
	var buildErr *BuildError
	if errors.As(err, &buildErr) {
		return buildErr.Output
	}
	return ""
}
