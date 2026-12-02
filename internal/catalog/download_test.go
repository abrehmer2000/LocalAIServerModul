package catalog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"localaiserver/internal/management"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestResolveRequiresImmutableCommitSizeAndHash(t *testing.T) {
	for _, valid := range []bool{true, false} {
		sha := strings.Repeat("a", 64)
		if !valid {
			sha = ""
		}
		payload, _ := json.Marshal(map[string]any{
			"sha":      strings.Repeat("b", 40),
			"siblings": []any{map[string]any{"rfilename": Default().Filename, "size": 123, "lfs": map[string]any{"sha256": sha}}},
		})
		c := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
		})}
		m, err := Resolve(context.Background(), c, DefaultAlias)
		if valid && (err != nil || !ValidModel(m)) {
			t.Fatal("valid metadata rejected", err)
		}
		if !valid && err == nil {
			t.Fatal("unverifiable model accepted")
		}
	}
}

func TestResolveDiscoversSingleModelFile(t *testing.T) {
	lfs := map[string]any{"sha256": strings.Repeat("c", 64)}
	resolve := func(names ...string) (string, error) {
		var sib []any
		for _, n := range names {
			sib = append(sib, map[string]any{"rfilename": n, "size": 99, "lfs": lfs})
		}
		payload, _ := json.Marshal(map[string]any{"sha": strings.Repeat("d", 40), "siblings": sib})
		c := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if !strings.Contains(r.URL.Path, "google/gemma-4-31B-it-qat-q4_0-gguf") {
				t.Errorf("unexpected repository %s", r.URL.Path)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
		})}
		m, err := Resolve(context.Background(), c, "gemma-4-31b")
		if err == nil && !ValidModel(m) {
			t.Fatal("resolved model not valid")
		}
		return m.Filename, err
	}
	if name, err := resolve(
		"README.md",
		"mmproj-model-f16.gguf",
		"gemma-4-31B_q4_0-it.gguf",
	); err != nil || name != "gemma-4-31B_q4_0-it.gguf" {
		t.Fatal("discovery failed:", name, err)
	}
	if _, err := resolve("a.gguf", "b.gguf"); err == nil {
		t.Fatal("ambiguous repository accepted")
	}
	if _, err := resolve("README.md"); err == nil {
		t.Fatal("repository without model accepted")
	}
	m := management.Model{
		ID:         "gemma-4-31b",
		Repository: "google/gemma-4-31B-it-qat-q4_0-gguf",
		Filename:   "../x.gguf",
		Commit:     strings.Repeat("d", 40),
		SHA256:     strings.Repeat("c", 64),
		Size:       1,
	}
	if ValidModel(m) {
		t.Fatal("path traversal filename accepted")
	}
	m.Filename = "mmproj-x.gguf"
	if ValidModel(m) {
		t.Fatal("projector accepted as model")
	}
}
