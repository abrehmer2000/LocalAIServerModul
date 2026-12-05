package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
)

// embeddingRAMReserve is what the chat engine leaves free for the embedding engine (small model, KV cache, buffers).
const embeddingRAMReserve = 2 << 30

// companion is the second enrolled node of this machine: it serves the embedding model next to the chat model,
// so a single machine can run RAG. It has its own identity and engine port; the central sees it as another node.
type companion struct {
	cancel context.CancelFunc
	done   chan struct{}
	runner *agent.Runner
}

func (c *companion) stop() {
	if c.cancel == nil {
		return
	}
	c.cancel()
	<-c.done
	c.cancel = nil
}

func (a *localAgent) embeddingState() string { return filepath.Join(a.dir, "embedding", "agent.json") }

// startEmbedding requires a.mu to be held and the chat runner to be started.
func (a *localAgent) startEmbedding() error {
	engineURL, err := agent.OffsetEngineURL(a.settings.Engine, agent.CompanionPortOffset)
	if err != nil {
		return err
	}
	r, err := agent.New(a.embeddingState(), engineURL)
	if err != nil {
		return err
	}
	state, err := agent.Load(a.embeddingState())
	if err != nil || state.Identity.Node.Connection != "outbound" {
		r.Close()
		return errors.New("outbound_identity_required")
	}
	node := state.Identity.Node
	r.Manager = agent.NewModelManager(a.settings.Models, a.settings.Binary, engineURL, node.UpstreamModel, node.Capacity,
		agent.WithRuntimeDir(filepath.Join(a.dir, "runtimes")))
	r.Manager.ExistingModel = a.settings.EmbeddingModel
	ctx, cancel := context.WithCancel(a.ctx)
	a.embed = companion{cancel: cancel, done: make(chan struct{}), runner: r}
	go runOutbound(ctx, cancel, r, a.embed.done)
	return nil
}

type embeddingRequest struct {
	Bundle control.Bundle `json:"bundle"`
	// Model is the path of the operator's embedding GGUF; the central always requires it.
	Model string `json:"model,omitempty"`
}

// setupEmbedding enrolls the embedding node (a connection file made for the embedding alias) next to the connected chat node.
func (a *localAgent) setupEmbedding(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runner == nil {
		writeLocalJSON(w, 409, map[string]string{"error": "chat_node_required"})
		return
	}
	var in embeddingRequest
	if !decodeBody(w, r, 64<<10, &in) || in.Bundle.Version != 1 || validateExistingModel(in.Model) != nil {
		writeLocalJSON(w, 400, map[string]string{"error": "invalid_request"})
		return
	}
	if _, e := os.Stat(a.embeddingState()); e == nil {
		writeLocalJSON(w, 409, map[string]string{"error": "already_connected"})
		return
	}
	if err := a.auditSettingsChange(r.Context()); err != nil {
		writeAPIError(w, err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(a.embeddingState()), 0700); err != nil {
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
		return
	}
	if err := a.joinCentral(r.Context(), in.Bundle, a.embeddingState()); err != nil {
		writeAPIError(w, err)
		return
	}
	// The chat engine restarts so its RAM plan accounts for the embedding engine.
	a.stopRunner()
	settings := a.settings
	settings.EmbeddingModel = in.Model
	if err := a.persistAndStart(settings); err != nil {
		writeAPIError(w, err)
		return
	}
	writeLocalJSON(w, 201, map[string]bool{"connected": true})
}

// disconnectEmbedding removes the companion: its identity is deleted and the chat engine restarts without the RAM reserve.
// The answer carries the companion's node id so the central can revoke it.
func (a *localAgent) disconnectEmbedding(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := os.Stat(a.embeddingState()); err != nil {
		writeLocalJSON(w, 409, map[string]string{"error": "embedding_not_connected"})
		return
	}
	state, loadErr := agent.Load(a.embeddingState())
	if err := a.auditSettingsChange(r.Context()); err != nil {
		writeAPIError(w, err)
		return
	}
	a.stopRunner()
	removeErr := os.RemoveAll(filepath.Dir(a.embeddingState()))
	settings := a.settings
	if removeErr == nil {
		settings.EmbeddingModel = ""
	}
	// The chat engine must run again even if the companion's files could not be removed.
	startErr := a.persistAndStart(settings)
	switch {
	case removeErr != nil:
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
	case startErr != nil:
		writeAPIError(w, startErr)
	default:
		nodeID := ""
		if loadErr == nil {
			nodeID = state.Identity.Node.ID
		}
		writeLocalJSON(w, 200, map[string]any{"disconnected": true, "node_id": nodeID})
	}
}
