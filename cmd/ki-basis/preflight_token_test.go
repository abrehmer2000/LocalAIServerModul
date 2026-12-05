package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHasGGUFMagic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		content string
		want    bool
	}{"ok.gguf": {"GGUF\x03\x00\x00\x00", true}, "text.gguf": {"hello world", false}, "short.gguf": {"GG", false}} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := hasGGUFMagic(path); got != tc.want {
			t.Fatalf("%s: got %v want %v", name, got, tc.want)
		}
	}
	if hasGGUFMagic(filepath.Join(dir, "missing")) {
		t.Fatal("missing file accepted")
	}
}
