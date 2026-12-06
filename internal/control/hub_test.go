package control_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"localaiserver/internal/catalog"
	"localaiserver/internal/control"
	"localaiserver/internal/management"
)

const (
	hubCommit = "0123456789abcdef0123456789abcdef01234567"
	hubSHA    = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
)

// fakeHub answers like the Hugging Face model API for the repository acme/Tiny-GGUF.
func fakeHub(t *testing.T) *httptest.Server {
	t.Helper()
	file := func(name, sha string) map[string]any {
		return map[string]any{"rfilename": name, "size": 4096, "lfs": map[string]any{"sha256": sha, "size": 4096}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/models/acme/Tiny-GGUF") {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": hubCommit, "gated": false, "cardData": map[string]any{"license": "apache-2.0"},
			"siblings": []any{
				file("Tiny-Q4_0.gguf", hubSHA), file("Tiny-Q8_0.gguf", strings.Repeat("b", 64)),
				file("Tiny-Q8_0-v2.gguf", strings.Repeat("c", 64)),
				map[string]any{"rfilename": "Tiny-F16.gguf", "size": 5}, // no LFS pointer: not verifiable
			},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHubLibraryNeedsExactApproval(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	control.SetHubBaseForTest(f.control, fakeHub(t).URL)

	status, data := f.admin("POST", "/admin/hub/resolve", `{"ref":"hf.co/acme/Tiny-GGUF:Q4_0"}`)
	var c catalog.HubCandidate
	if status != 200 || json.Unmarshal(data, &c) != nil || c.Model.SHA256 != hubSHA || c.Model.Commit != hubCommit ||
		c.Profile.Source != catalog.HubSource || c.Profile.License != "apache-2.0" {
		t.Fatalf("resolve: %d %s", status, data)
	}
	if _, ok := catalog.Lookup(c.Model.ID); ok {
		t.Fatal("resolving alone must not change the catalog")
	}
	body := func(approve string) string {
		return `{"ref":"hf.co/acme/Tiny-GGUF:Q4_0","commit":"` + hubCommit + `","approve_sha256":"` + approve + `"}`
	}
	for _, wrong := range []string{"", strings.Repeat("a", 64), hubSHA[:63], strings.ToUpper(hubSHA)} {
		status, data = f.admin("POST", "/admin/hub/approve", body(wrong))
		if status != 409 || !strings.Contains(string(data), "hub_approval_required") {
			t.Fatalf("approval %q: %d %s", wrong, status, data)
		}
	}
	noCommit := `{"ref":"acme/Tiny-GGUF:Q4_0","approve_sha256":"` + hubSHA + `"}`
	if status, _ = f.admin("POST", "/admin/hub/approve", noCommit); status != 400 {
		t.Fatalf("approval without commit: %d", status)
	}
	if _, ok := catalog.Lookup(c.Model.ID); ok {
		t.Fatal("refused approvals changed the catalog")
	}
	if status, data = f.admin("POST", "/admin/hub/approve", body(hubSHA)); status != 201 {
		t.Fatalf("approve: %d %s", status, data)
	}
	if status, _ = f.admin("POST", "/admin/hub/approve", body(hubSHA)); status != 201 { // repeating is harmless
		t.Fatalf("approve again: %d", status)
	}
	_, data = f.admin("GET", "/admin/overview", "")
	if !strings.Contains(string(data), `"alias":"`+c.Model.ID+`"`) || !strings.Contains(string(data), `"source":"huggingface"`) {
		t.Fatalf("overview misses the library model: %s", data)
	}

	// The approved entry behaves like a catalog model: nodes use it with the pinned artifact, flagged as library model.
	f.enrollOutbound("hub-node", c.Model.ID)
	if status, data = f.admin("POST", "/admin/nodes/hub-node/action", `{"action":"download"}`); status != 202 {
		t.Fatalf("action: %d %s", status, data)
	}
	var plan management.Plan
	if json.Unmarshal(data, &plan) != nil || plan.Model != c.Model || !catalog.ValidModel(plan.Model) {
		t.Fatalf("plan %s", data)
	}
}

func TestHubLibraryRefusals(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	control.SetHubBaseForTest(f.control, fakeHub(t).URL)
	for body, want := range map[string]string{
		`{"ref":"hf.co/../etc:Q4"}`:                           "hub_ref_invalid",
		`{"ref":"acme/Tiny-GGUF","file":"../x.gguf"}`:         "hub_ref_invalid",
		`{"ref":"acme/Tiny-GGUF:Q8_0"}`:                       "hub_ambiguous",
		`{"ref":"acme/Tiny-GGUF:Q2_K"}`:                       "hub_no_match",
		`{"ref":"acme/Tiny-GGUF:F16"}`:                        "hub_missing_integrity",
		`{"ref":"acme/Missing:Q4_0"}`:                         "hub_not_found",
		`{"ref":"acme/Tiny-GGUF","file":"Tiny-Q8_0-v2.gguf"}`: "",
	} {
		status, data := f.admin("POST", "/admin/hub/resolve", body)
		if want == "" && status != 200 || want != "" && (status < 400 || !strings.Contains(string(data), want)) {
			t.Errorf("%s: %d %s, want %s", body, status, data, want)
		}
	}
	if status, data := f.admin("POST", "/admin/hub/resolve", `{"ref":"acme/Tiny-GGUF:Q8_0"}`); status != 409 ||
		!strings.Contains(string(data), "Tiny-Q8_0-v2.gguf") || !strings.Contains(string(data), `"files"`) {
		t.Errorf("choices missing: %d %s", status, data)
	}
	// An alias already used by a catalog entry cannot be taken over.
	if err := catalog.AddHub(catalog.Profile{
		Name: "x", Alias: "tiny-gguf-q4_0", Class: catalog.ClassStandard, Repository: "other/Tiny-GGUF", Filename: "Tiny-Q4_0.gguf",
		License: "mit", Source: catalog.HubSource, Commit: hubCommit, SHA256: strings.Repeat("d", 64),
	}); err != nil {
		t.Fatal(err)
	}
	status, data := f.admin("POST", "/admin/hub/approve",
		`{"ref":"acme/Tiny-GGUF:Q4_0","commit":"`+hubCommit+`","approve_sha256":"`+hubSHA+`"}`)
	if status != 409 || !strings.Contains(string(data), "hub_alias_taken") {
		t.Errorf("collision: %d %s", status, data)
	}
}
