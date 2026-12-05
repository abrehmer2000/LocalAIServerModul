package agent

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"localaiserver/internal/engine"
	"localaiserver/internal/gguf"
)

// loadModelMeta reads the GGUF header of the model for KV-cache sizing and KV type selection.
// It returns nil (the engine package then keeps its fixed heuristics and q8_0) when the file cannot be read
// or lacks the attention metadata.
func loadModelMeta(path string) *engine.ModelMeta {
	md, err := gguf.ReadFile(path)
	if err != nil {
		slog.Warn("model metadata unreadable; using fixed engine sizing", "error", err)
		return nil
	}
	return modelMetaFrom(md)
}

// embeddingPooling returns the --pooling value an embedding model needs: llama-server refuses to serve
// /v1/embeddings without pooling, so a file that declares none gets mean pooling; otherwise "" keeps its default.
func embeddingPooling(path string) string {
	if md, err := gguf.ReadFile(path); err == nil && md.PoolingType > 0 {
		return ""
	}
	return "mean"
}

// findMMProj returns a multimodal projector GGUF (file name contains "mmproj") next to the model, or "".
// The operator places it there on purpose, so no hash is pinned.
func findMMProj(modelPath string) string {
	if modelPath == "" {
		return ""
	}
	dir := filepath.Dir(modelPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		n := strings.ToLower(e.Name())
		if !e.IsDir() && strings.Contains(n, "mmproj") && strings.HasSuffix(n, ".gguf") {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

func modelMetaFrom(md gguf.Metadata) *engine.ModelMeta {
	if _, _, ok := md.HeadDims(); !ok {
		slog.Warn("model has no attention metadata; using fixed engine sizing", "architecture", md.Architecture)
		return nil
	}
	elems, _ := md.KVElementsPerToken() // 0 (unknown) keeps the slot heuristics but still selects the KV type
	return &engine.ModelMeta{KVElemsPerToken: elems, QuantizableKV: md.QuantizableKV(), TrainCtx: md.ContextLength}
}
