package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFindMMProjCatalogModelsDoNotShareProjectors(t *testing.T) {
	dir := t.TempDir()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	touch(t, filepath.Join(dir, a+".gguf"))
	touch(t, filepath.Join(dir, b+".gguf"))
	touch(t, filepath.Join(dir, a+".mmproj.gguf"))
	if got := findMMProj(filepath.Join(dir, a+".gguf")); got != filepath.Join(dir, a+".mmproj.gguf") {
		t.Errorf("a: %q", got)
	}
	if got := findMMProj(filepath.Join(dir, b+".gguf")); got != "" {
		t.Errorf("b must not borrow a's projector: %q", got)
	}
}

func TestFindMMProjOwnFolder(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "my.gguf")
	touch(t, model)
	touch(t, filepath.Join(dir, "mmproj-F16.gguf"))
	if got := findMMProj(model); got != filepath.Join(dir, "mmproj-F16.gguf") {
		t.Errorf("single file: %q", got)
	}
	touch(t, filepath.Join(dir, "mmproj-BF16.gguf"))
	if got := findMMProj(model); got != "" {
		t.Errorf("ambiguous: %q", got)
	}
	touch(t, filepath.Join(dir, "my.mmproj.gguf"))
	if got := findMMProj(model); got != filepath.Join(dir, "my.mmproj.gguf") {
		t.Errorf("exact name wins: %q", got)
	}
}
