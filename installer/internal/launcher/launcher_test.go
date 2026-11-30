package launcher

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localaiserver/installer/internal/core"
)

// With LAUNCHER_TEST_CORE set, the test binary plays the core program: the
// Zentrale runs until stopped; the agent crashes on its first start (marked
// by a file) and then runs until stopped.
func TestMain(m *testing.M) {
	if marker := os.Getenv("LAUNCHER_TEST_CORE"); marker != "" {
		if len(os.Args) > 1 && os.Args[1] == "agent-ui" {
			if _, err := os.Stat(marker); os.IsNotExist(err) {
				os.WriteFile(marker, nil, 0o600)
				os.Exit(2)
			}
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testConfig(t *testing.T, enrolled bool) (Config, string) {
	dataDir := t.TempDir()
	c := Config{
		Role:    RoleAllInOne,
		Central: core.Central{Dir: filepath.Join(dataDir, "Zentrale"), UIPort: 3000, GatewayPort: 8443},
		Agent:   core.Agent{Dir: filepath.Join(dataDir, "agent")},
	}
	if enrolled {
		if err := os.MkdirAll(c.Agent.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(c.Agent.Dir, "agent.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return c, dataDir
}

func TestConfigRoundTripAndValidation(t *testing.T) {
	c, dataDir := testConfig(t, false)
	if _, err := LoadConfig(dataDir); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing config: %v", err)
	}
	if err := SaveConfig(dataDir, c); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(dataDir)
	if err != nil || got.Central != c.Central || got.Agent != c.Agent {
		t.Fatalf("loaded %+v, %v", got, err)
	}
	if info, _ := os.Stat(configPath(dataDir)); info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("config readable by others: %v", info.Mode())
	}
	for name, content := range map[string]string{
		"unknown role":       `{"schema":1,"role":"unknown","agent":{"dir":"/a"}}`,
		"no agent dir":       `{"schema":1,"role":"agent"}`,
		"all-in-one without": `{"schema":1,"role":"all-in-one","agent":{"dir":"/a"}}`,
		"future schema":      `{"schema":2,"role":"agent","agent":{"dir":"/a"}}`,
	} {
		if err := os.WriteFile(configPath(dataDir), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(dataDir); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	agentOnly := Config{Role: RoleAgent, Agent: c.Agent}
	if err := SaveConfig(dataDir, agentOnly); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(configPath(dataDir)); strings.Contains(string(raw), "central") {
		t.Errorf("agent role stores an empty Zentrale:\n%s", raw)
	}
	if _, err := LoadConfig(dataDir); err != nil {
		t.Errorf("agent role: %v", err)
	}
}

func TestServicesFollowRoleAndEnrollment(t *testing.T) {
	names := func(c Config) string {
		var out []string
		for _, s := range (&Supervisor{Config: c}).services() {
			out = append(out, s.name)
		}
		return strings.Join(out, ",")
	}
	for _, enrolled := range []bool{false, true} {
		c, _ := testConfig(t, enrolled)
		want := map[bool]string{false: "zentrale", true: "zentrale,agent"}[enrolled]
		if got := names(c); got != want {
			t.Errorf("all-in-one, enrolled=%t: %s, want %s", enrolled, got, want)
		}
		c.Role, c.Central = RoleAgent, core.Central{}
		if got := names(c); got != "agent" {
			t.Errorf("agent role, enrolled=%t: %s, want agent", enrolled, got)
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSupervisorRestartsCrashesReportsAndStops(t *testing.T) {
	c, dataDir := testConfig(t, true)
	t.Setenv("LAUNCHER_TEST_CORE", filepath.Join(dataDir, "crashed-once"))
	s := &Supervisor{Program: os.Args[0], DataDir: dataDir, Config: c, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background()) }()

	ctx := context.Background()
	waitFor(t, "agent restarted after its crash", func() bool {
		status, err := GetStatus(ctx, dataDir)
		return err == nil && len(status.Services) == 2 &&
			status.Services[1].Restarts == 1 && status.Services[1].State == "running"
	})

	second := &Supervisor{Program: os.Args[0], DataDir: dataDir, Config: c, Log: s.Log}
	if err := second.Run(ctx); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second supervisor: %v, want ErrAlreadyRunning", err)
	}

	stopCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := Stop(stopCtx, dataDir); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := GetStatus(ctx, dataDir); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("status after stop: %v", err)
	}
	if err := Stop(ctx, dataDir); err != nil {
		t.Fatalf("stopping twice: %v", err)
	}
}

func TestControlRejectsWrongToken(t *testing.T) {
	_, dataDir := testConfig(t, false)
	control, err := startControl(dataDir, func() []ServiceStatus { return nil }, func() { t.Error("stopped without token") })
	if err != nil {
		t.Fatal(err)
	}
	defer control.close()
	raw, _ := os.ReadFile(controlPath(dataDir))
	tampered := []byte(string(raw[:len(raw)-3]) + `x"}`)
	if err := os.WriteFile(controlPath(dataDir), tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := controlRequest(context.Background(), dataDir, "POST", "/stop"); err == nil {
		t.Fatal("request with wrong token accepted")
	}
}

func TestStaleControlFileMeansNotRunningButAHeldLockDoesNot(t *testing.T) {
	_, dataDir := testConfig(t, false)
	stale := `{"url":"http://127.0.0.1:1","token":"x"}` // nothing listens on port 1
	if err := os.WriteFile(controlPath(dataDir), []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := GetStatus(context.Background(), dataDir); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("stale file: %v, want ErrNotRunning", err)
	}
	release, err := lock(filepath.Join(dataDir, "launcher.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := GetStatus(context.Background(), dataDir); err == nil || errors.Is(err, ErrNotRunning) {
		t.Fatalf("held lock without answer: %v, want a real error", err)
	}
}
