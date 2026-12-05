package catalog

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"localaiserver/internal/management"
)

func entry(mut func(m map[string]string)) string {
	m := map[string]string{
		"name":       "Beispiel",
		"alias":      "beispiel-modell",
		"class":      "gross",
		"repository": "beispiel-org/beispiel-modell-GGUF",
		"filename":   "beispiel-q4.gguf",
		"license":    "Apache-2.0",
	}
	if mut != nil {
		mut(m)
	}
	var parts []string
	for k, v := range m {
		parts = append(parts, `"`+k+`":"`+v+`"`)
	}
	return "[{" + strings.Join(parts, ",") + "}]"
}

func TestLoadLocalValidation(t *testing.T) {
	cases := []struct {
		name string
		mut  func(map[string]string)
		ok   bool
	}{
		{"good", nil, true},
		{"bad repo", func(m map[string]string) { m["repository"] = "no-slash" }, false},
		{"repo traversal", func(m map[string]string) { m["repository"] = "../x" }, false},
		{"filename traversal", func(m map[string]string) { m["filename"] = "../evil.gguf" }, false},
		{"filename not gguf", func(m map[string]string) { m["filename"] = "x.bin" }, false},
		{"duplicate alias", func(m map[string]string) { m["alias"] = DefaultAlias }, false},
		{"bad class", func(m map[string]string) { m["class"] = "huge" }, false},
		{"no license", func(m map[string]string) { m["license"] = "" }, false},
		{"bad alias", func(m map[string]string) { m["alias"] = "Bad Alias!" }, false},
	}
	for _, c := range cases {
		ResetLocal()
		p := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(p, []byte(entry(c.mut)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := LoadLocal(p); (err == nil) != c.ok {
			t.Fatalf("%s: err=%v", c.name, err)
		}
	}
	ResetLocal()
	if err := LoadLocal(filepath.Join(t.TempDir(), "missing.json")); err != nil {
		t.Fatal("missing file must be fine", err)
	}
}

func TestValidModelOnlyAfterLoad(t *testing.T) {
	ResetLocal()
	defer ResetLocal()
	m := management.Model{
		ID:         "beispiel-modell",
		Repository: "beispiel-org/beispiel-modell-GGUF",
		Filename:   "beispiel-q4.gguf",
		Commit:     strings.Repeat("b", 40),
		SHA256:     strings.Repeat("a", 64),
		Size:       1 << 30,
	}
	if ValidModel(m) {
		t.Fatal("unknown model accepted")
	}
	p := filepath.Join(t.TempDir(), "c.json")
	_ = os.WriteFile(p, []byte(entry(nil)), 0600)
	if err := LoadLocal(p); err != nil {
		t.Fatal(err)
	}
	if !ValidModel(m) {
		t.Fatal("loaded model rejected")
	}
	m.Repository = "beispiel-org/anderes"
	if ValidModel(m) {
		t.Fatal("repository mismatch accepted")
	}
}

func TestLoadLocalCtxBoundsAndPermissions(t *testing.T) {
	defer ResetLocal()
	for v, ok := range map[string]bool{"511": false, "512": true, "131072": true, "131073": false, "0": true} {
		ResetLocal()
		p := filepath.Join(t.TempDir(), "c.json")
		js := strings.Replace(entry(nil), "}]", `,"recommended_ctx_per_slot":`+v+"}]", 1)
		_ = os.WriteFile(p, []byte(js), 0600)
		if err := LoadLocal(p); (err == nil) != ok {
			t.Fatalf("ctx %s: err=%v", v, err)
		}
	}
	if runtime.GOOS != "windows" {
		for mode, ok := range map[os.FileMode]bool{0o666: false, 0o664: false, 0o644: true, 0o600: true} {
			ResetLocal()
			p := filepath.Join(t.TempDir(), "c.json")
			_ = os.WriteFile(p, []byte(entry(nil)), 0600)
			_ = os.Chmod(p, mode)
			if err := LoadLocal(p); (err == nil) != ok {
				t.Fatalf("mode %o: err=%v", mode, err)
			}
		}
	}
}

func TestLocalFileEntryNeedsLocalRepository(t *testing.T) {
	t.Cleanup(func() { _ = setLocal(nil) })
	p := Profile{Name: "Zweites Modell", Alias: "local-gguf-2", Class: ClassStandard, Repository: LocalRepository,
		Filename: "second.gguf", License: "Betreiber", Local: true}
	if err := setLocal([]Profile{p}); err != nil {
		t.Fatalf("local entry rejected: %v", err)
	}
	p.Repository = "other-org/other-repo"
	if err := setLocal([]Profile{p}); err == nil {
		t.Fatal("a local entry must not name a download repository")
	}
}
