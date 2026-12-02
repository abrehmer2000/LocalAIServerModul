package central

import (
	"localaiserver/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFirstRunConfigUsesLoadDefaults(t *testing.T) {
	dir := t.TempDir()
	first, _, err := localConfiguration(dir, 8443)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if first.TimeoutSeconds != 900 || first.MaxBodyBytes != 8<<20 || first.MaxOutputTokens != 32768 || first.QueueMaxPerKey != 128 {
		t.Fatalf("first run limits: %+v", first)
	}
	if first.TimeoutSeconds != loaded.TimeoutSeconds || first.MaxBodyBytes != loaded.MaxBodyBytes ||
		first.MaxOutputTokens != loaded.MaxOutputTokens || first.QueueMaxPerKey != loaded.QueueMaxPerKey ||
		first.QueueWaitSeconds != loaded.QueueWaitSeconds {
		t.Fatal("first run differs from Load")
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if !strings.Contains(string(raw), `"timeout_seconds": 0`) {
		t.Fatal("limits must stay unset in the written file")
	}
}
