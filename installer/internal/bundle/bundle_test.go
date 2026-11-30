package bundle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/installer/internal/gobuild"
	"localaiserver/installer/internal/platform"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/source"
)

// fakeBuilder writes an empty program, or fails for the target named in fail.
type fakeBuilder struct {
	built []string
	fail  string
}

func (f *fakeBuilder) Build(_ context.Context, t gobuild.Target) error {
	if t.Output == f.fail {
		return &gobuild.BuildError{Target: t, Err: errors.New("exit status 1"), Output: "main.go:3: undefined: x"}
	}
	f.built = append(f.built, t.Output)
	return os.WriteFile(t.Output, nil, 0o755)
}

func TestComponentsMatchTheCoreProgramLayout(t *testing.T) {
	layout := source.Layout{Root: "/src"}
	staging := filepath.FromSlash("/stage")
	got := map[string]string{}
	for _, c := range Components(layout, platform.WindowsAMD64, staging) {
		got[c.ID] = c.Target.Output
		if c.Target.Dir != layout.Root || c.Target.Package != source.CorePackage {
			t.Errorf("%s builds %s in %s", c.ID, c.Target.Package, c.Target.Dir)
		}
	}
	want := map[string]string{
		"core":              filepath.Join(staging, "ki-basis.exe"),
		"core-gui":          filepath.Join(staging, "KI-Basis-Manager.exe"),
		"agent-linux-amd64": filepath.Join(staging, "agents", "linux-amd64", "ki-basis"),
		"agent-linux-arm64": filepath.Join(staging, "agents", "linux-arm64", "ki-basis"),
	}
	if len(got) != len(want) {
		t.Fatalf("components %v, want %v", got, want)
	}
	for id, path := range want {
		if got[id] != path {
			t.Errorf("%s writes %q, want %q", id, got[id], path)
		}
	}
}

func TestBuildCreatesDirectoriesAndReportsEachStep(t *testing.T) {
	staging := t.TempDir()
	components := Components(source.Layout{Root: "/src"}, platform.Host(), staging)
	tracker := progress.New(Steps(components))
	builder := &fakeBuilder{}
	if err := Build(context.Background(), builder, components, tracker); err != nil {
		t.Fatal(err)
	}
	if len(builder.built) != len(components) {
		t.Fatalf("built %d of %d components", len(builder.built), len(components))
	}
	if phase := tracker.Snapshot().Phase; phase != progress.Completed {
		t.Fatalf("phase %s, want completed", phase)
	}
}

func TestBuildStopsAtFirstFailureWithCompilerOutput(t *testing.T) {
	staging := t.TempDir()
	components := Components(source.Layout{Root: "/src"}, platform.Host(), staging)
	tracker := progress.New(Steps(components))
	builder := &fakeBuilder{fail: components[1].Target.Output}
	if err := Build(context.Background(), builder, components, tracker); err == nil {
		t.Fatal("Build succeeded despite a failing component")
	}
	steps := tracker.Snapshot().Steps
	if steps[1].Status != progress.Failed || !strings.Contains(steps[1].Detail, "undefined: x") {
		t.Fatalf("failed step %+v lacks compiler output", steps[1])
	}
	if steps[2].Status != progress.Pending {
		t.Fatalf("step after failure is %s, want pending", steps[2].Status)
	}
}

func TestResetStagingRemovesOldPrograms(t *testing.T) {
	staging := filepath.Join(t.TempDir(), "staging")
	old := filepath.Join(staging, "agents", "linux-amd64", "ki-basis")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ResetStaging(staging); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(staging)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging not empty: %v %v", entries, err)
	}
}

func TestOnlyWindowsGetsAConsoleFreeProgram(t *testing.T) {
	for _, p := range []platform.Platform{platform.LinuxAMD64, platform.DarwinARM64, platform.WindowsARM64} {
		gui := 0
		for _, c := range Components(source.Layout{Root: "/src"}, p, "/stage") {
			if c.Target.GUI {
				gui++
			}
		}
		if want := map[bool]int{true: 1, false: 0}[p.OS == "windows"]; gui != want {
			t.Errorf("%s: %d console-free programs, want %d", p, gui, want)
		}
	}
}

// Windows and macOS file systems ignore case: two programs whose names differ
// only in case would overwrite each other in the program directory.
func TestProgramNamesDifferBeyondCase(t *testing.T) {
	for _, p := range platform.Supported() {
		seen := map[string]string{}
		for _, c := range Components(source.Layout{Root: "/src"}, p, "/stage") {
			folded := strings.ToLower(c.Target.Output)
			if other, clash := seen[folded]; clash {
				t.Errorf("%s: %s and %s differ only in case", p, other, c.Target.Output)
			}
			seen[folded] = c.Target.Output
		}
	}
}
