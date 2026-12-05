package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutostartFlag(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if autostartDisabled(dir) {
		t.Fatal("no flag must mean autostart on")
	}
	if err := setAutostartFlag(dir, false); err != nil || !autostartDisabled(dir) {
		t.Fatalf("disable: %v", err)
	}
	if err := setAutostartFlag(dir, true); err != nil || autostartDisabled(dir) {
		t.Fatalf("enable: %v", err)
	}
	if err := setAutostartFlag(dir, true); err != nil {
		t.Fatalf("enable twice: %v", err)
	}
}

func TestSkipAgentStart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	agent := serviceOptions{role: roleAgent, dir: dir}
	if !skipAgentStart(agent) {
		t.Fatal("unconnected agent must exit cleanly")
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if skipAgentStart(agent) {
		t.Fatal("connected agent without flag must start")
	}
	if err := setAutostartFlag(dir, false); err != nil {
		t.Fatal(err)
	}
	if !skipAgentStart(agent) {
		t.Fatal("agent with flag must exit cleanly")
	}
	if skipAgentStart(serviceOptions{role: roleZentrale, dir: dir}) {
		t.Fatal("the flag never applies to the Zentrale")
	}
}

func TestShouldSkipServiceStart(t *testing.T) {
	t.Parallel()
	boot := []string{"KI-Basis-Agent"}
	onDemand := []string{"KI-Basis-Agent", onDemandStartArg}
	cases := []struct {
		name      string
		args      []string
		connected bool
		off       bool
		want      bool
	}{
		{"Boot, unverbunden", boot, false, false, true},
		{"Boot, Autostart aus", boot, true, true, true},
		{"Boot, verbunden", boot, true, false, false},
		{"gezielt, unverbunden", onDemand, false, false, false},
		{"gezielt, Autostart aus", onDemand, true, true, false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		if c.connected {
			if err := os.WriteFile(filepath.Join(dir, "agent.json"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if c.off {
			if err := setAutostartFlag(dir, false); err != nil {
				t.Fatal(err)
			}
		}
		if got := shouldSkipServiceStart(c.args, serviceOptions{role: roleAgent, dir: dir}); got != c.want {
			t.Errorf("%s: skip = %v, want %v", c.name, got, c.want)
		}
	}
}
