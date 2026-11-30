// Package bundle defines which programs make up a KI-Basis installation and
// builds them into a staging directory, from which they are installed.
//
// The staging directory mirrors the installed program directory, because the
// core finds its companions relative to its own executable:
//
//	ki-basis[.exe]                 the core program for this computer
//	KI-Basis-Manager.exe           Windows only: the same without console window,
//	                               started by the shortcuts
//	agents/linux-amd64/ki-basis    agents the SSH assistant copies to servers
//	agents/linux-arm64/ki-basis    (see remote_setup.go in the core)
//	runtime/llama-server[.exe]     the inference engine (added by package engine)
package bundle

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"localaiserver/installer/internal/gobuild"
	"localaiserver/installer/internal/platform"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/source"
)

// File names in the program directory.
const (
	coreProgram = "ki-basis" // the core, without extension
	// GUIProgram is the core without console window on Windows. Its name must
	// not differ from another program's only in case: Windows file names are
	// case-insensitive, and "KI-Basis.exe" would overwrite "ki-basis.exe".
	GUIProgram = "KI-Basis-Manager.exe"
	EngineDir  = "runtime" // where the core looks for llama-server
)

// Component is one program of the installation.
type Component struct {
	ID     string
	Title  string // shown to the user, in German
	Target gobuild.Target
}

// Builder compiles one target; *gobuild.Toolchain implements it.
type Builder interface {
	Build(ctx context.Context, target gobuild.Target) error
}

// Reporter receives progress; *progress.Tracker implements it.
type Reporter interface {
	Start(id string)
	Succeed(id string)
	Fail(id, detail string)
}

// CoreProgram returns the file name of the core program on p.
func CoreProgram(p platform.Platform) string {
	return p.Executable(coreProgram)
}

// Components lists the programs a computer of platform host needs.
func Components(layout source.Layout, host platform.Platform, stagingDir string) []Component {
	components := []Component{{
		ID:    "core",
		Title: "KI-Basis bauen",
		Target: gobuild.Target{
			Dir:      layout.Root,
			Package:  source.CorePackage,
			Platform: host,
			Output:   filepath.Join(stagingDir, CoreProgram(host)),
		},
	}}
	if host.OS == "windows" {
		components = append(components, Component{
			ID:    "core-gui",
			Title: "Programmstart für Windows bauen",
			Target: gobuild.Target{
				Dir:      layout.Root,
				Package:  source.CorePackage,
				Platform: host,
				Output:   filepath.Join(stagingDir, GUIProgram),
				GUI:      true,
			},
		})
	}
	agents := []struct {
		platform platform.Platform
		label    string
	}{
		{platform.LinuxAMD64, "Intel/AMD"},
		{platform.LinuxARM64, "ARM"},
	}
	for _, a := range agents {
		components = append(components, Component{
			ID:    "agent-" + a.platform.String(),
			Title: fmt.Sprintf("Agent für Linux-Server (%s) bauen", a.label),
			Target: gobuild.Target{
				Dir:      layout.Root,
				Package:  source.CorePackage,
				Platform: a.platform,
				Output:   filepath.Join(stagingDir, "agents", a.platform.String(), CoreProgram(a.platform)),
			},
		})
	}
	return components
}

// Steps returns one progress step per component, in build order.
func Steps(components []Component) []progress.Step {
	steps := make([]progress.Step, len(components))
	for i, c := range components {
		steps[i] = progress.Step{ID: c.ID, Title: c.Title}
	}
	return steps
}

// ResetStaging empties dir so that no program from an earlier run survives.
func ResetStaging(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o755)
}

// Build builds the components in order and stops at the first failure.
func Build(ctx context.Context, b Builder, components []Component, r Reporter) error {
	for _, c := range components {
		r.Start(c.ID)
		if err := build(ctx, b, c); err != nil {
			r.Fail(c.ID, describe(err))
			return fmt.Errorf("%s: %w", c.ID, err)
		}
		r.Succeed(c.ID)
	}
	return nil
}

func build(ctx context.Context, b Builder, c Component) error {
	if err := os.MkdirAll(filepath.Dir(c.Target.Output), 0o755); err != nil {
		return err
	}
	return b.Build(ctx, c.Target)
}

// describe adds the compiler output, which is what a supporter needs to see.
func describe(err error) string {
	if output := gobuild.BuildOutput(err); output != "" {
		return err.Error() + "\n\n" + output
	}
	return err.Error()
}
