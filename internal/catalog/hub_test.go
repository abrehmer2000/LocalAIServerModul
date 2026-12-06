package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"localaiserver/internal/config"
)

const (
	hubCommit = "0123456789abcdef0123456789abcdef01234567"
	hubSHA    = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
)

func TestParseHubRef(t *testing.T) {
	good := map[string]HubRef{
		"hf.co/acme/Tiny-GGUF:Q4_K_M":               {Repo: "acme/Tiny-GGUF", Quant: "Q4_K_M"},
		"https://huggingface.co/acme/Tiny-GGUF:IQ3": {Repo: "acme/Tiny-GGUF", Quant: "IQ3"},
		"acme/Tiny.v2_GGUF":                         {Repo: "acme/Tiny.v2_GGUF"},
		"  hf.co/acme/tiny ":                        {Repo: "acme/tiny"},
	}
	for in, want := range good {
		if got, err := ParseHubRef(in, ""); err != nil || got != want {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{
		"", "acme", "hf.co/acme", "acme/", "/tiny", "hf.co/../tiny", "acme/../x", "a/b/c", "acme/tiny:", "acme/tiny:Q4/../x",
		"acme/tiny:Q4 K", "acme/ti ny", "acme/tiny;rm", "acme/.hidden", "..", "acme/tiny:" + strings.Repeat("Q", 41),
		"https://evil.example/acme/tiny", "acme/tiny?x=1", "acme/tiny%2e%2e",
	} {
		if _, err := ParseHubRef(in, ""); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	for _, file := range []string{"../x.gguf", "dir/x.gguf", "x.bin", "mmproj-x.gguf", "x .gguf", ".gguf"} {
		if _, err := ParseHubRef("acme/tiny", file); err == nil {
			t.Errorf("file %q accepted", file)
		}
	}
	if r, err := ParseHubRef("acme/tiny", "tiny-Q8_0.gguf"); err != nil || r.File != "tiny-Q8_0.gguf" {
		t.Errorf("file: %+v %v", r, err)
	}
}

func TestHubAliasIsValidAndStable(t *testing.T) {
	for _, in := range [][2]string{{"acme/Tiny-GGUF", "Q4_K_M"}, {"o/Ä_ö ü!!", "x"}, {"o/" + strings.Repeat("a", 300), "Q8_0"}} {
		a := HubAlias(in[0], in[1])
		if !config.ValidID(a) || a != strings.ToLower(a) {
			t.Errorf("alias %q invalid", a)
		}
	}
	if a := HubAlias("acme/Tiny-GGUF", "Q4_K_M"); a != "tiny-gguf-q4_k_m" {
		t.Error(a)
	}
	if a, ok := HubAliasOf("hf.co/acme/Tiny-GGUF:Q4_K_M"); !ok || a != "tiny-gguf-q4_k_m" {
		t.Error(a, ok)
	}
	for _, r := range []string{"chat", "hf.co/acme/tiny", "hf.co/../x:Q4", "acme/tiny:Q4"} {
		if _, ok := HubAliasOf(r); ok {
			t.Errorf("%q treated as hub reference", r)
		}
	}
}

// hubAPI answers like huggingface.co/api/models/<repo>[/revision/<sha>]?blobs=true.
func hubAPI(t *testing.T, siblings []map[string]any, extra map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/models/acme/Tiny-GGUF") || r.URL.Query().Get("blobs") != "true" {
			http.NotFound(w, r)
			return
		}
		body := map[string]any{
			"id": "acme/Tiny-GGUF", "sha": hubCommit, "gated": false, "private": false, "siblings": siblings,
			"cardData": map[string]any{"license": "apache-2.0"}, "tags": []string{"gguf", "license:apache-2.0"},
		}
		for k, v := range extra {
			body[k] = v
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sib(name string, size int64, sha string) map[string]any {
	s := map[string]any{"rfilename": name}
	if sha != "" {
		s["size"], s["lfs"] = size, map[string]any{"sha256": sha, "size": size, "pointerSize": 134}
	}
	return s
}

func resolveHub(t *testing.T, srv *httptest.Server, ref, file, commit string) (HubCandidate, error) {
	t.Helper()
	r, err := ParseHubRef(ref, file)
	if err != nil {
		t.Fatal(err)
	}
	return ResolveHub(context.Background(), srv.Client(), srv.URL, r, commit)
}

func TestResolveHubPicksTheMatchingQuantization(t *testing.T) {
	srv := hubAPI(t, []map[string]any{
		sib("README.md", 10, ""), sib("Tiny-Q4_K_M.gguf", 4<<30, hubSHA), sib("Tiny-Q4_K.gguf", 3<<30, strings.Repeat("b", 64)),
		sib("Tiny-IQ4_K_M.gguf", 1, strings.Repeat("c", 64)), sib("sub/Tiny-Q4_K_M.gguf", 1, strings.Repeat("d", 64)),
		sib("mmproj-Tiny-Q4_K_M.gguf", 1, strings.Repeat("e", 64)),
	}, nil)
	c, err := resolveHub(t, srv, "hf.co/acme/Tiny-GGUF:q4_k_m", "", "")
	if err != nil {
		t.Fatal(err)
	}
	m, p := c.Model, c.Profile
	if m.Filename != "Tiny-Q4_K_M.gguf" || m.SHA256 != hubSHA || m.Commit != hubCommit || m.Size != 4<<30 ||
		!m.Hub || m.ID != "tiny-gguf-q4_k_m" {
		t.Fatalf("model %+v", m)
	}
	if p.Source != HubSource || p.License != "apache-2.0" || p.Commit != hubCommit || p.SHA256 != hubSHA || p.MinRAMBytes != 8<<30 ||
		p.Quantization != "q4_k_m · GGUF" {
		t.Fatalf("profile %+v", p)
	}
	if !ValidModel(m) {
		t.Fatal("candidate not valid for the agent")
	}
	// The pinned revision is requested by commit and must answer with that commit.
	if _, err = resolveHub(t, srv, "acme/Tiny-GGUF", "Tiny-Q4_K.gguf", hubCommit); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("f", 40)
	if _, err = resolveHub(t, srv, "acme/Tiny-GGUF", "Tiny-Q4_K.gguf", other); err == nil {
		t.Fatal("a different commit answered for a pinned revision")
	}
}

func TestResolveHubByFileNameDerivesQuantization(t *testing.T) {
	srv := hubAPI(t, []map[string]any{sib("Tiny-Q8_0.gguf", 5, hubSHA), sib("Tiny-Q4_0.gguf", 5, hubSHA)}, nil)
	c, err := resolveHub(t, srv, "acme/Tiny-GGUF", "Tiny-Q8_0.gguf", "")
	if err != nil || c.Model.ID != "tiny-gguf-q8_0" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestResolveHubRefusals(t *testing.T) {
	two := []map[string]any{sib("A-Q4_K_M.gguf", 1, hubSHA), sib("B-Q4_K_M.gguf", 1, hubSHA)}
	cases := []struct {
		name     string
		siblings []map[string]any
		extra    map[string]any
		ref      string
		want     string
	}{
		{"mehrere Treffer", two, nil, "acme/Tiny-GGUF:Q4_K_M", "hub_ambiguous"},
		{"ohne Quant mehrere Dateien", two, nil, "acme/Tiny-GGUF", "hub_ambiguous"},
		{"keine Datei passt", two, nil, "acme/Tiny-GGUF:Q8_0", "hub_no_match"},
		{"ohne LFS-Prüfsumme", []map[string]any{sib("A-Q4_K_M.gguf", 1, "")}, nil, "acme/Tiny-GGUF:Q4_K_M",
			"hub_missing_integrity"},
		{"kaputte Prüfsumme", []map[string]any{sib("A-Q4_K_M.gguf", 1, "XYZ")}, nil, "acme/Tiny-GGUF:Q4_K_M", "hub_missing_integrity"},
		{"Größe 0", []map[string]any{sib("A-Q4_K_M.gguf", 0, hubSHA)}, nil, "acme/Tiny-GGUF:Q4_K_M", "hub_missing_integrity"},
		{"geteilte Datei", []map[string]any{sib("A-Q4_K_M-00001-of-00002.gguf", 1, hubSHA)}, nil, "acme/Tiny-GGUF:Q4_K_M", "hub_no_match"},
		{"gesperrtes Repository", two[:1], map[string]any{"gated": "manual"}, "acme/Tiny-GGUF:Q4_K_M", "hub_gated"},
		{"unbekanntes Repository", two[:1], nil, "acme/Missing:Q4_K_M", "hub_not_found"},
		{"ohne Commit", two[:1], map[string]any{"sha": "main"}, "acme/Tiny-GGUF:Q4_K_M", "catalog_invalid"},
	}
	for _, c := range cases {
		_, err := resolveHub(t, hubAPI(t, c.siblings, c.extra), c.ref, "", "")
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
	}
	_, err := resolveHub(t, hubAPI(t, two, nil), "acme/Tiny-GGUF:Q4_K_M", "", "")
	var amb *HubAmbiguousError
	if !errors.As(err, &amb) || len(amb.Files) != 2 || amb.Files[0] != "A-Q4_K_M.gguf" {
		t.Errorf("Auswahl fehlt: %v", err)
	}
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	r, _ := ParseHubRef("acme/x", "")
	if _, err = ResolveHub(context.Background(), down.Client(), down.URL, r, ""); err == nil || err.Error() != "catalog_unreachable" {
		t.Errorf("unreachable: %v", err)
	}
}

func TestResolveHubLicenseFallbacks(t *testing.T) {
	sibs := []map[string]any{sib("A-Q4_0.gguf", 1, hubSHA)}
	for extra, want := range map[string]string{"tag": "mit", "none": "unbekannt", "weird": "unbekannt"} {
		body := map[string]any{"cardData": map[string]any{}, "tags": []string{}}
		switch extra {
		case "tag":
			body["tags"] = []string{"license:mit"}
		case "weird":
			body["cardData"] = map[string]any{"license": "<script>"}
		}
		c, err := resolveHub(t, hubAPI(t, sibs, body), "acme/Tiny-GGUF:Q4_0", "", "")
		if err != nil || c.Profile.License != want {
			t.Errorf("%s: %q %v", extra, c.Profile.License, err)
		}
	}
}

func TestHubEntriesJoinTheCatalog(t *testing.T) {
	defer SetHub(nil)
	srv := hubAPI(t, []map[string]any{sib("Tiny-Q4_0.gguf", 7, hubSHA)}, nil)
	c, err := resolveHub(t, srv, "acme/Tiny-GGUF:Q4_0", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = AddHub(c.Profile); err != nil {
		t.Fatal(err)
	}
	if err = AddHub(c.Profile); err != nil || len(List()) != len(builtin)+1 {
		t.Fatalf("repeat must be a no-op: %v %d", err, len(List()))
	}
	if p, ok := Lookup(c.Model.ID); !ok || p.Source != HubSource {
		t.Fatal("not in catalog")
	}
	// A different file under the same alias, or an alias of a built-in model, is refused.
	clash := c.Profile
	clash.SHA256 = strings.Repeat("a", 64)
	if err = AddHub(clash); err == nil || err.Error() != "hub_alias_taken" {
		t.Errorf("clash: %v", err)
	}
	clash = c.Profile
	clash.Alias = DefaultAlias
	if err = AddHub(clash); err == nil || err.Error() != "hub_alias_taken" {
		t.Errorf("builtin clash: %v", err)
	}
	// Local entries cannot take a library alias either.
	taken := Profile{Name: "x", Alias: c.Model.ID, Class: ClassStandard, Repository: "a/b", Filename: "x.gguf", License: "x"}
	if err = setLocal([]Profile{taken}); err == nil {
		t.Error("local entry took a library alias")
	}
	// An unpinned or foreign entry is not a library entry.
	bad := c.Profile
	bad.Alias, bad.Commit = "other-alias", ""
	if AddHub(bad) == nil {
		t.Error("unpinned entry accepted")
	}
}

func TestValidModelRefusesLibraryEntryWithoutHubFlag(t *testing.T) {
	defer SetHub(nil)
	srv := hubAPI(t, []map[string]any{sib("Tiny-Q4_0.gguf", 7, hubSHA)}, nil)
	c, _ := resolveHub(t, srv, "acme/Tiny-GGUF:Q4_0", "", "")
	if err := AddHub(c.Profile); err != nil {
		t.Fatal(err)
	}
	m := c.Model
	m.Hub = false // the same artifact, passed off as an ordinary catalog model
	if ValidModel(m) {
		t.Error("library entry accepted without Hub")
	}
}

func TestValidModelForLibraryModels(t *testing.T) {
	defer SetHub(nil)
	srv := hubAPI(t, []map[string]any{sib("Tiny-Q4_0.gguf", 7, hubSHA)}, nil)
	c, _ := resolveHub(t, srv, "acme/Tiny-GGUF:Q4_0", "", "")
	m := c.Model
	if !ValidModel(m) { // an agent knows no entry: the pinned descriptor alone must pass
		t.Fatal("agent rejects a pinned library model")
	}
	mut := map[string]func(*HubCandidate){
		"alias eines Katalogmodells": func(c *HubCandidate) { c.Model.ID = DefaultAlias },
		"Pfad":                       func(c *HubCandidate) { c.Model.Filename = "../x.gguf" },
		"Projektor":                  func(c *HubCandidate) { c.Model.Filename = "mmproj-x.gguf" },
		"Repository":                 func(c *HubCandidate) { c.Model.Repository = "a/../b" },
		"Commit":                     func(c *HubCandidate) { c.Model.Commit = "main" },
		"Prüfsumme":                  func(c *HubCandidate) { c.Model.SHA256 = "abc" },
		"Größe":                      func(c *HubCandidate) { c.Model.Size = 0 },
		"Embedding":                  func(c *HubCandidate) { c.Model.Embedding = true },
	}
	for name, f := range mut {
		x := c
		f(&x)
		if ValidModel(x.Model) {
			t.Errorf("%s accepted", name)
		}
	}
	// With the entry in the catalog, a changed artifact under that alias is refused as well.
	if err := AddHub(c.Profile); err != nil {
		t.Fatal(err)
	}
	m.SHA256 = strings.Repeat("a", 64)
	if ValidModel(m) {
		t.Error("hash differing from the approved entry accepted")
	}
	if _, ok := ProjectorFor(c.Model); ok {
		t.Error("library models have no projector")
	}
}
