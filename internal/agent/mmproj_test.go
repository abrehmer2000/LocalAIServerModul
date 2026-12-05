package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindMMProj(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "gemma.gguf")
	if got := findMMProj(model); got != "" {
		t.Fatalf("no projector expected, got %q", got)
	}
	proj := filepath.Join(dir, "mmproj-gemma-F16.gguf")
	for _, f := range []string{model, proj} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := findMMProj(model); got != proj {
		t.Fatalf("got %q, want %q", got, proj)
	}
}
