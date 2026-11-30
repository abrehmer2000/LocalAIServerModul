package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localaiserver/installer/internal/core"
	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/launcher"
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
	want := ",hardware,check,engine,stop,backup,programs,entries,central,agent,start,finish"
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

// enrolledAgent writes an agent identity that connects to gateway.
func enrolledAgent(t *testing.T, dir, gateway string) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"gateway": gateway, "identity": map[string]any{"node": map[string]string{"id": "laptop"}}})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRoleChangesThatWouldBreakTheConnectionAreRefused(t *testing.T) {
	cases := map[string]struct {
		previous launcher.Role
		gateway  string
		chosen   launcher.Role
		refused  bool
	}{
		"keep all-in-one":                {launcher.RoleAllInOne, "https://127.0.0.1:8443", launcher.RoleAllInOne, false},
		"agent of own Zentrale to agent": {launcher.RoleAllInOne, "https://127.0.0.1:8443", launcher.RoleAgent, true},
		"agent elsewhere to all-in-one":  {launcher.RoleAgent, "https://zentrale.example:8443", launcher.RoleAllInOne, true},
		"agent elsewhere stays agent":    {launcher.RoleAgent, "https://zentrale.example:8443", launcher.RoleAgent, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			l := testLayout(t)
			config := launcher.Config{
				Role:    c.previous,
				Central: core.Central{Dir: filepath.Join(l.DataDir, "Zentrale"), UIPort: 3000, GatewayPort: 8443},
				Agent:   core.Agent{Dir: filepath.Join(l.DataDir, "agent")},
			}
			if err := launcher.SaveConfig(l.DataDir, config); err != nil {
				t.Fatal(err)
			}
			enrolledAgent(t, config.Agent.Dir, c.gateway)
			s := NewInstallation(Config{Target: l})
			s.role = c.chosen
			if err := s.planLocal(); (err != nil) != c.refused {
				t.Fatalf("refused=%t, want %t: %v", err != nil, c.refused, err)
			}
		})
	}
}

func TestRollBackRestoresProgramsAndData(t *testing.T) {
	l := testLayout(t)
	place := func(version string) {
		staging := t.TempDir()
		touchWith(t, filepath.Join(staging, "ki-basis"), version)
		installer := filepath.Join(t.TempDir(), "installer")
		touch(t, installer)
		if err := install.Place(l, staging, installer); err != nil {
			t.Fatal(err)
		}
	}
	database := filepath.Join(l.DataDir, "Zentrale", "gateway.db")

	place("old")
	touchWith(t, database, "old data")
	backup, err := install.BackupData(l, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	place("new")
	touchWith(t, database, "migrated by the new version")

	s := NewInstallation(Config{Target: l})
	s.backup = backup
	err = s.rollBack(context.Background(), errors.New("start failed"))

	var hint interface{ UserHint() string }
	if !errors.As(err, &hint) {
		t.Fatalf("rollback result %v carries no hint for the user", err)
	}
	if data, _ := os.ReadFile(filepath.Join(l.ProgramDir, "ki-basis")); string(data) != "old" {
		t.Errorf("programs %q, want old", data)
	}
	if data, _ := os.ReadFile(database); string(data) != "old data" {
		t.Errorf("data %q, want old data", data)
	}
}

func TestSkippedStepsAreReportedAsSuch(t *testing.T) {
	tracker := progress.New([]progress.Step{{ID: "x", Title: "X"}})
	if err := reportStep(tracker, "x", func() (string, error) { return "", skip("nicht nötig") }); err != nil {
		t.Fatal(err)
	}
	if step := tracker.Snapshot().Steps[0]; step.Status != progress.Skipped || step.Note != "nicht nötig" {
		t.Fatalf("step %+v", step)
	}
}

func touchWith(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRoleConflictStopsBeforeAnythingChanges(t *testing.T) {
	l := testLayout(t)
	config := launcher.Config{Role: launcher.RoleAgent, Agent: core.Agent{Dir: filepath.Join(l.DataDir, "agent")}}
	if err := launcher.SaveConfig(l.DataDir, config); err != nil {
		t.Fatal(err)
	}
	enrolledAgent(t, config.Agent.Dir, "https://zentrale.example:8443")

	s := NewInstallation(Config{Source: source.Layout{Root: "/src"}, Target: l})
	tracker := progress.New(s.Steps())
	s.Reporter = tracker
	if err := s.Install(context.Background(), launcher.RoleAllInOne); err == nil {
		t.Fatal("conflicting role accepted")
	}
	for _, step := range tracker.Snapshot().Steps {
		switch step.ID {
		case stepCheck:
			if step.Status != progress.Failed {
				t.Errorf("check step %s", step.Status)
			}
		case stepEngine, stepStop, stepPrograms:
			if step.Status != progress.Pending {
				t.Errorf("%s ran (%s) although the choice was refused", step.ID, step.Status)
			}
		}
	}
}

func TestRecoverLeavesAFreshInstallationFailureAsItIs(t *testing.T) {
	s := NewInstallation(Config{Target: testLayout(t)})
	cause := errors.New("download failed")
	if err := s.recover(context.Background(), cause); err != cause {
		t.Fatalf("recover changed the error to %v", err)
	}
}
