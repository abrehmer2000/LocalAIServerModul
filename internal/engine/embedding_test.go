package engine

import (
	"slices"
	"testing"
)

func TestArgsEmbedding(t *testing.T) {
	a := Args(Profile{Embedding: true, Pooling: "mean"}, "m.gguf", "alias", "127.0.0.1", "9")
	if !slices.Contains(a, "--embeddings") || slices.Contains(a, "--jinja") {
		t.Fatalf("args %v", a)
	}
	if i := slices.Index(a, "--pooling"); i < 0 || a[i+1] != "mean" {
		t.Fatalf("pooling missing: %v", a)
	}
	a = Args(Profile{Embedding: true}, "m.gguf", "alias", "127.0.0.1", "9")
	if slices.Contains(a, "--pooling") {
		t.Fatalf("model default pooling expected: %v", a)
	}
	if a = Args(Profile{}, "m.gguf", "alias", "127.0.0.1", "9"); slices.Contains(a, "--embeddings") {
		t.Fatalf("chat engine must not embed: %v", a)
	}
}
