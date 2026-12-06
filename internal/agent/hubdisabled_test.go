package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/management"
)

func hubPlan() *management.Plan {
	return &management.Plan{Generation: "g1", Action: "download", Model: management.Model{
		ID: "tiny-q4_0", Repository: "acme/Tiny", Filename: "Tiny-Q4_0.gguf", Hub: true,
		Commit: strings.Repeat("a", 40), SHA256: strings.Repeat("b", 64), Size: 1 << 20,
	}}
}

func TestAgentRefusesLibraryModelsWhenSwitchedOff(t *testing.T) {
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", "tiny-q4_0", 1, WithoutHubModels(true))
	defer m.Close()
	if !m.Report().NoHubModels {
		t.Fatal("the setting must be reported so the dashboard stops offering library models")
	}
	m.Apply(context.Background(), hubPlan())
	waitFor(t, func() bool { return m.Report().State == management.StateError })
	if got := m.Report().Error; got != management.ErrHubModelsDisabled {
		t.Fatalf("error %q", got)
	}
}

func TestAgentAllowsLibraryModelsByDefault(t *testing.T) {
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", "tiny-q4_0", 1)
	defer m.Close()
	if m.Report().NoHubModels {
		t.Fatal("library models must be allowed unless switched off")
	}
	m.Apply(context.Background(), hubPlan())
	waitFor(t, func() bool { return m.Report().Generation == "g1" })
	time.Sleep(200 * time.Millisecond) // the plan is checked before anything is downloaded
	if got := m.Report().Error; got == management.ErrHubModelsDisabled || got == management.ErrInvalidModel {
		t.Fatalf("a valid library plan was refused: %q", got)
	}
}
