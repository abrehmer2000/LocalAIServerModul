package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutostartEntryStartsBackgroundMode(t *testing.T) {
	l := testLayout(t)
	if err := EnableAutostart(l); err != nil {
		t.Fatal(err)
	}
	entry, err := os.ReadFile(filepath.Join(l.AutostartDir, autostartEntry))
	if err != nil {
		t.Fatal(err)
	}
	want := `Exec="` + filepath.Join(l.ProgramDir, "ki-basis-launcher") + `" "--background"`
	if !strings.Contains(string(entry), want) {
		t.Fatalf("autostart entry:\n%s\nwant line %s", entry, want)
	}
	for range 2 { // removing twice must succeed
		if err := DisableAutostart(l); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(l.AutostartDir, autostartEntry)); !os.IsNotExist(err) {
		t.Fatal("autostart entry left behind")
	}
}
