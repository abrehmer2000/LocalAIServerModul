package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallApplicationStartsTheUninstaller(t *testing.T) {
	l := testLayout(t)
	if err := CreateEntries(l); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(uninstallBundle(l), "Contents", "MacOS", "uninstall")
	raw, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "ki-basis-installer' -uninstall") {
		t.Fatalf("script:\n%s", raw)
	}
	if out, err := exec.Command("plutil", "-lint", filepath.Join(uninstallBundle(l), "Contents", "Info.plist")).CombinedOutput(); err != nil {
		t.Fatalf("Info.plist invalid: %s", out)
	}
	if err := RemoveEntries(l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(uninstallBundle(l)); !os.IsNotExist(err) {
		t.Fatal("uninstall application left behind")
	}
}

func TestShellQuoteKeepsTheShellOut(t *testing.T) {
	quoted := shellQuote(`/Users/o'neil/$(rm -rf ~)/x`)
	out, err := exec.Command("sh", "-c", "printf %s "+quoted).Output()
	if err != nil || string(out) != `/Users/o'neil/$(rm -rf ~)/x` {
		t.Fatalf("round trip %q, %v", out, err)
	}
}
