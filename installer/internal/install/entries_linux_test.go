package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopExecQuotesAndEscapes(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"plain":     {[]string{"/opt/ki-basis"}, `"/opt/ki-basis"`},
		"spaces":    {[]string{"/home/ada/My Apps/ki-basis", "-uninstall"}, `"/home/ada/My Apps/ki-basis" "-uninstall"`},
		"specials":  {[]string{"/a/$HOME/`x`/\"q\""}, "\"/a/\\\\$HOME/\\\\`x\\\\`/\\\\\"q\\\\\"\""},
		"backslash": {[]string{`/a\b`}, `"/a\\\\b"`},
		"percent":   {[]string{"/100%/ki"}, `"/100%%/ki"`},
	}
	for name, c := range cases {
		got, err := desktopExec(c.args...)
		if err != nil || got != c.want {
			t.Errorf("%s: got %s (%v), want %s", name, got, err, c.want)
		}
	}
	if _, err := desktopExec("/a\nInjected=1"); err == nil {
		t.Error("newline accepted; it would add a line to the desktop file")
	}
}

func TestCreateAndRemoveMenuEntries(t *testing.T) {
	l := testLayout(t)
	if err := CreateEntries(l); err != nil {
		t.Fatal(err)
	}
	app, err := os.ReadFile(filepath.Join(l.EntryDir, appEntry))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(app), `Exec="`+filepath.Join(l.ProgramDir, "ki-basis-launcher")+`"`) {
		t.Errorf("menu entry does not start the launcher:\n%s", app)
	}
	uninstall, _ := os.ReadFile(filepath.Join(l.EntryDir, uninstallEntry))
	if !strings.Contains(string(uninstall), `ki-basis-installer" "-uninstall"`) {
		t.Errorf("uninstall entry:\n%s", uninstall)
	}
	if err := RemoveEntries(l); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(l.EntryDir); len(entries) != 0 {
		t.Fatalf("entries left: %v", entries)
	}
	if err := RemoveEntries(l); err != nil {
		t.Fatalf("removing twice must succeed: %v", err)
	}
}
