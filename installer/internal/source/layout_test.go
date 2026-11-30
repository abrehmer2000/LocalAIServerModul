package source

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func makeTree(t *testing.T, goMod string, dirs ...string) string {
	t.Helper()
	root := t.TempDir()
	if goMod != "" {
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLocateAcceptsCompleteTree(t *testing.T) {
	root := makeTree(t, "// comment\nmodule localaiserver\n\ngo 1.23.0\n", "cmd/ki-basis", "installer")
	l, err := Locate(root)
	if err != nil {
		t.Fatal(err)
	}
	if l.InstallerDir() != filepath.Join(root, "installer") {
		t.Errorf("InstallerDir = %q", l.InstallerDir())
	}
}

func TestLocateRejectsIncompleteTrees(t *testing.T) {
	cases := map[string]string{
		"no go.mod":      makeTree(t, "", "cmd/ki-basis", "installer"),
		"other module":   makeTree(t, "module example.com/other\n", "cmd/ki-basis", "installer"),
		"no core":        makeTree(t, "module localaiserver\n", "installer"),
		"no installer":   makeTree(t, "module localaiserver\n", "cmd/ki-basis"),
		"no module line": makeTree(t, "go 1.23.0\n", "cmd/ki-basis", "installer"),
	}
	for name, root := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Locate(root); !errors.Is(err, ErrNotSourceTree) {
				t.Fatalf("Locate error = %v, want ErrNotSourceTree", err)
			}
		})
	}
}

// The real repository must always satisfy Locate; the installer depends on it.
func TestLocateAcceptsThisRepository(t *testing.T) {
	if _, err := Locate(filepath.Join("..", "..", "..")); err != nil {
		t.Fatal(err)
	}
}
