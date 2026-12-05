package agent

import (
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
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

// catalogName matches the "<sha256>.gguf" names of catalog models, which all share one folder.
var catalogName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// findMMProj returns the multimodal projector of the model, or "". Catalog models share one folder, so the
// projector must be named "<model>.mmproj.gguf" next to the model file. A model with an own name may instead
// rely on a single mmproj file in its folder; with several it gets none, since any pick could be wrong.
// The operator places the file on purpose, so no hash is pinned.
func findMMProj(modelPath string) string {
	if modelPath == "" {
		return ""
	}
	stem := strings.TrimSuffix(modelPath, filepath.Ext(modelPath))
	if exact := stem + ".mmproj.gguf"; fileExists(exact) {
		return exact
	}
	if catalogName.MatchString(filepath.Base(stem)) {
		return ""
	}
	dir := filepath.Dir(modelPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var found []string
	for _, e := range entries {
		n := strings.ToLower(e.Name())
		if !e.IsDir() && strings.Contains(n, "mmproj") && strings.HasSuffix(n, ".gguf") {
			found = append(found, e.Name())
		}
	}
	if len(found) > 1 {
		slog.Warn("several mmproj files next to the model; none used (name it <model>.mmproj.gguf)", "dir", dir, "count", len(found))
		return ""
	}
	if len(found) == 1 {
		return filepath.Join(dir, found[0])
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
