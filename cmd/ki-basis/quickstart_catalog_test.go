package main

import (
	"os"
	"path/filepath"
	"testing"

	"localaiserver/internal/catalog"
)

func TestQuickstartLoadsLocalCatalog(t *testing.T) {
	defer func() { _ = catalog.LoadLocal(filepath.Join(os.TempDir(), "ki-basis-no-such-catalog.json")) }()
	dir := t.TempDir()
	if err := loadQuickstartCatalog(dir, ""); err != nil {
		t.Fatal("missing file must be fine:", err)
	}
	good := `[{"name":"X","alias":"x-model","class":"standard","repository":"o/r","filename":"x.gguf","license":"MIT"}]`
	p := filepath.Join(dir, "catalog.local.json")
	if err := os.WriteFile(p, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadQuickstartCatalog(dir, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.Lookup("x-model"); !ok {
		t.Fatal("entry not loaded")
	}
	if err := os.WriteFile(p, []byte(`[{"alias":"bad"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadQuickstartCatalog(dir, ""); err == nil {
		t.Fatal("invalid catalog accepted")
	}
}
