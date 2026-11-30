package gobuild

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/installer/internal/platform"
)

// newTestToolchain uses the go command that runs the tests. All tests share
// one cache directory so the standard library is compiled only once.
func newTestToolchain(t *testing.T) *Toolchain {
	t.Helper()
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go command not on PATH")
	}
	tc, err := New(goBinary, sharedCache)
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

var sharedCache string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gobuild-test-*")
	if err != nil {
		panic(err)
	}
	sharedCache = dir
	code := m.Run()
	os.RemoveAll(dir) // -modcacherw keeps the module cache deletable
	os.Exit(code)
}

func writeModule(t *testing.T, mainSource string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":  "module example.com/hello\n\ngo 1.24\n",
		"main.go": mainSource,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBuildProducesProgramForRequestedPlatform(t *testing.T) {
	tc := newTestToolchain(t)
	dir := writeModule(t, "package main\n\nfunc main() {}\n")
	for _, p := range []platform.Platform{platform.Host(), platform.WindowsARM64} {
		out := filepath.Join(t.TempDir(), p.Executable("hello"))
		if err := tc.Build(context.Background(), Target{Dir: dir, Package: ".", Platform: p, Output: out}); err != nil {
			t.Fatalf("%s: %v\n%s", p, err, BuildOutput(err))
		}
		if info, err := os.Stat(out); err != nil || info.Size() == 0 {
			t.Fatalf("%s: no program written: %v", p, err)
		}
	}
}

func TestBuildReportsCompilerOutput(t *testing.T) {
	tc := newTestToolchain(t)
	dir := writeModule(t, "package main\n\nfunc main() { undefinedName() }\n")
	err := tc.Build(context.Background(), Target{Dir: dir, Package: ".", Platform: platform.Host(), Output: filepath.Join(t.TempDir(), "x")})
	var buildErr *BuildError
	if !errors.As(err, &buildErr) {
		t.Fatalf("error %v, want BuildError", err)
	}
	if !strings.Contains(BuildOutput(err), "undefinedName") {
		t.Fatalf("output does not name the error:\n%s", BuildOutput(err))
	}
}

func TestBuildStopsWhenCancelled(t *testing.T) {
	tc := newTestToolchain(t)
	dir := writeModule(t, "package main\n\nfunc main() {}\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := tc.Build(ctx, Target{Dir: dir, Package: ".", Platform: platform.Host(), Output: filepath.Join(t.TempDir(), "x")})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context.Canceled", err)
	}
}

func TestNewRejectsMissingGoBinary(t *testing.T) {
	if _, err := New(filepath.Join(t.TempDir(), "missing-go"), t.TempDir()); err == nil {
		t.Fatal("New accepted a missing go binary")
	}
}

// The bootstrap scripts build the installer itself and must be exactly as
// hermetic as the builds the installer runs later.
func TestBootstrapScriptsUseSameSettings(t *testing.T) {
	for _, script := range []string{"bootstrap-unix.sh", "bootstrap-windows.ps1"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "bootstrap", script))
		if err != nil {
			t.Fatal(err)
		}
		for _, setting := range Settings("cache", platform.Host()) {
			key, _, _ := strings.Cut(setting, "=")
			if !strings.Contains(string(raw), key+"=") {
				t.Errorf("%s does not set %s", script, key)
			}
		}
	}
}
