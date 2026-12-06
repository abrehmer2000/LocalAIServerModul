package catalog

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHubQuantComesFromTheFile(t *testing.T) {
	srv := hubAPI(t, []map[string]any{sib("Tiny-Q4_0.gguf", 7, hubSHA), sib("Tiny-Q8_0.gguf", 9, strings.Repeat("b", 64))}, nil)
	// An explicit file that is not the named quantization must not get that quantization's alias.
	if _, err := resolveHub(t, srv, "acme/Tiny-GGUF:Q4_0", "Tiny-Q8_0.gguf", ""); err == nil || err.Error() != "hub_quant_mismatch" {
		t.Fatalf("mismatch: %v", err)
	}
	c, err := resolveHub(t, srv, "acme/Tiny-GGUF:Q8_0", "Tiny-Q8_0.gguf", "")
	if err != nil || c.Model.ID != "tiny-gguf-q8_0" {
		t.Fatalf("matching file: %+v %v", c.Model, err)
	}
	// Without a quantization in the reference the alias follows the file.
	if c, err = resolveHub(t, srv, "acme/Tiny-GGUF", "Tiny-Q8_0.gguf", ""); err != nil || c.Model.ID != "tiny-gguf-q8_0" {
		t.Fatalf("file only: %+v %v", c.Model, err)
	}
}

func TestHubWithoutQuantPrefersTheOllamaDefault(t *testing.T) {
	srv := hubAPI(t, []map[string]any{
		sib("Tiny-Q8_0.gguf", 9, strings.Repeat("b", 64)), sib("Tiny-Q4_K_M.gguf", 7, hubSHA),
		sib("Tiny-IQ4_K_M.gguf", 7, strings.Repeat("c", 64)),
	}, nil)
	c, err := resolveHub(t, srv, "acme/Tiny-GGUF", "", "")
	if err != nil || c.Model.Filename != "Tiny-Q4_K_M.gguf" || c.Model.ID != "tiny-gguf-q4_k_m" {
		t.Fatalf("default quant: %+v %v", c.Model, err)
	}
	srv = hubAPI(t, []map[string]any{sib("Tiny-Q8_0.gguf", 9, strings.Repeat("b", 64)), sib("Tiny-Q5_0.gguf", 7, hubSHA)}, nil)
	var amb *HubAmbiguousError
	if _, err = resolveHub(t, srv, "acme/Tiny-GGUF", "", ""); !errors.As(err, &amb) || len(amb.Files) != 2 {
		t.Fatalf("no default quant must stay ambiguous: %v", err)
	}
}

func TestHubPrivateRepository(t *testing.T) {
	for _, status := range []int{401, 403} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		_, err := resolveHub(t, srv, "acme/Tiny-GGUF:Q4_0", "", "")
		srv.Close()
		if err == nil || err.Error() != "hub_private" {
			t.Errorf("%d: %v", status, err)
		}
	}
}

func TestSetHubReportsCollisionsAndRemoveHub(t *testing.T) {
	defer SetHub(nil)
	srv := hubAPI(t, []map[string]any{sib("Tiny-Q4_0.gguf", 7, hubSHA)}, nil)
	c, _ := resolveHub(t, srv, "acme/Tiny-GGUF:Q4_0", "", "")
	clash := c.Profile
	clash.Alias = DefaultAlias
	if skipped := SetHub([]Profile{c.Profile, clash}); len(skipped) != 1 || skipped[0] != DefaultAlias {
		t.Fatalf("skipped %v", skipped)
	}
	if !RemoveHub(c.Profile.Alias) || RemoveHub(c.Profile.Alias) {
		t.Fatal("remove must succeed once")
	}
	if _, ok := Lookup(c.Profile.Alias); ok {
		t.Fatal("still listed")
	}
}
