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
	meta := modelMetaFrom(md)
	if meta != nil {
		meta.ProjBytes = projectorBytes(path)
	}
	return meta
}

// embeddingPooling returns the --pooling value an embedding model needs: llama-server refuses to serve
// /v1/embeddings without pooling, so a file that declares none gets mean pooling; otherwise "" keeps its default.
func embeddingPooling(path string) string {
	if md, err := gguf.ReadFile(path); err == nil && md.PoolingType > 0 {
		return ""
	}
	return "mean"
}

// findMMProj returns the multimodal projector "<model>.mmproj.gguf" next to the model, or "". Models live in the
// private models folder, where only the hash-pinned catalog flow places projectors; sidecar files the operator
// leaves next to their own GGUF are never picked up.
func findMMProj(modelPath string) string {
	if modelPath == "" {
		return ""
	}
	if exact := strings.TrimSuffix(modelPath, filepath.Ext(modelPath)) + ".mmproj.gguf"; fileExists(exact) {
		return exact
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// projectorBytes is the size of the model's projector file; the engine holds it in memory besides the model.
func projectorBytes(modelPath string) int64 {
	if info, err := os.Stat(findMMProj(modelPath)); err == nil {
		return info.Size()
	}
	return 0
}

func modelMetaFrom(md gguf.Metadata) *engine.ModelMeta {
	if _, _, ok := md.HeadDims(); !ok {
		slog.Warn("model has no attention metadata; using fixed engine sizing", "architecture", md.Architecture)
		return nil
	}
	elems, _ := md.KVElementsPerToken() // 0 (unknown) keeps the slot heuristics but still selects the KV type
	return &engine.ModelMeta{KVElemsPerToken: elems, QuantizableKV: md.QuantizableKV(), TrainCtx: md.ContextLength}
}
