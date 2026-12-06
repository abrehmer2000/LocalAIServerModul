package agent

import (
	"os"
	"path/filepath"
	"testing"

	"localaiserver/internal/management"
)

func TestOverlayReportsNothingForUnusableFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, path := range map[string]string{
		"relative":    "model.gguf",
		"missing":     filepath.Join(dir, "missing.gguf"),
		"not gguf":    write("text.gguf", "this is not a model file"),
		"wrong ext":   write("model.bin", "GGUF0000"),
		"a directory": dir,
	} {
		var l localFile
		var r management.Report
		overlayAfterProbe(&l, path, &r)
		if r.LocalError != management.ErrLocalUnusable || r.LocalName != "" || r.LocalSize != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}
