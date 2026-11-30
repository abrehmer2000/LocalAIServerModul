package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/platform"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/source"
)

func testLayout(t *testing.T) install.Layout {
	base := t.TempDir()
	return install.LayoutFor(platform.Host(), install.UserDirs{
		Home: base, Config: filepath.Join(base, "config"), Cache: filepath.Join(base, "cache"),
		LocalAppData: filepath.Join(base, "local"), StartMenu: filepath.Join(base, "start"), Desktop: filepath.Join(base, "desktop"),
	})
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRemovalKeepsDataUnlessAsked(t *testing.T) {
	if platform.Host().OS == "windows" {
		t.Skip("Windows entries need the real Start menu and registry; covered by the CI end-to-end test")
	}
	for _, removeData := range []bool{false, true} {
		l := testLayout(t)
		touch(t, filepath.Join(l.ProgramDir, "ki-basis"))
		touch(t, filepath.Join(l.DataDir, "agent", "agent.json"))
		touch(t, filepath.Join(l.CacheDir, "staging", "ki-basis"))
		tracker := progress.New(RemovalSteps())

		if err := (Removal{Target: l, Reporter: tracker}).Remove(context.Background(), removeData); err != nil {
			t.Fatal(err)
		}
		if snapshot := tracker.Snapshot(); snapshot.Phase != progress.Completed {
			t.Fatalf("removal steps %+v", snapshot.Steps)
		}
		_, dataErr := os.Stat(l.DataDir)
		if dataKept := dataErr == nil; dataKept == removeData {
			t.Errorf("removeData=%t: data kept=%t", removeData, dataKept)
		}
		for _, gone := range []string{l.Root, l.CacheDir} {
			if _, err := os.Stat(gone); !os.IsNotExist(err) {
				t.Errorf("%s survived uninstallation", gone)
			}
		}
	}
}

func TestInstallationStepsCoverBuildAndInstall(t *testing.T) {
	inst := NewInstallation(Config{Source: source.Layout{Root: "/src"}, Target: testLayout(t)})
	var ids []string
	for _, s := range inst.Steps() {
		ids = append(ids, s.ID)
	}
	got := strings.Join(ids, ",")
	want := ",hardware,stop,engine,programs,entries,central,agent,start,finish"
	if !strings.HasPrefix(got, "core,launcher,") || !strings.HasSuffix(got, want) {
		t.Fatalf("steps %s", got)
	}
}

func TestWhereToFindNamesEachSystemsPlace(t *testing.T) {
	cases := map[string]string{"windows": "Startmenü", "darwin": "Programme", "linux": "Anwendungsmenü"}
	for system, want := range cases {
		if got := WhereToFind(install.Layout{Platform: platform.Platform{OS: system}}); !strings.Contains(got, want) {
			t.Errorf("%s: %q does not mention %q", system, got, want)
		}
	}
}
