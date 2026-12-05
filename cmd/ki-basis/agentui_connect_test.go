package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A hand-over from the Zentrale carries no settings and must keep the agent's own model file.
func TestResolveConnectSettingsKeepsConfiguredModel(t *testing.T) {
	t.Parallel()
	model := filepath.Join(t.TempDir(), "m.gguf")
	if err := os.WriteFile(model, []byte("GGUF"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &localAgent{settings: agentSettings{Engine: "http://127.0.0.1:8082", Models: t.TempDir(), ExistingModel: model}}
	got, apiErr := a.resolveConnectSettings(agentSettings{})
	if apiErr != nil {
		t.Fatalf("resolve: %v", apiErr)
	}
	if got.ExistingModel != model || got.Engine != a.settings.Engine {
		t.Fatalf("settings not inherited: %+v", got)
	}
}
