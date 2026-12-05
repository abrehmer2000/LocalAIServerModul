package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDisconnectEmbeddingRemovesCompanion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := &localAgent{dir: dir, settings: agentSettings{Models: dir, EmbeddingModel: "/m/e.gguf"}}
	call := func() int {
		w := httptest.NewRecorder()
		a.disconnectEmbedding(w, httptest.NewRequest(http.MethodPost, "/setup/embedding/disconnect", nil))
		return w.Code
	}
	if code := call(); code != http.StatusConflict {
		t.Fatalf("without companion: %d", code)
	}
	if err := os.MkdirAll(filepath.Dir(a.embeddingState()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.embeddingState(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := call(); code != http.StatusOK {
		t.Fatalf("disconnect: %d", code)
	}
	if a.settings.EmbeddingModel != "" {
		t.Fatalf("embedding model kept: %q", a.settings.EmbeddingModel)
	}
	if _, err := os.Stat(filepath.Join(dir, "embedding")); !os.IsNotExist(err) {
		t.Fatalf("embedding directory still there: %v", err)
	}
	if a.settings.EmbeddingModel != "" {
		t.Fatalf("embedding model kept: %q", a.settings.EmbeddingModel)
	}
}
