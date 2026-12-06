package control_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"localaiserver/internal/catalog"
	"localaiserver/internal/control"
	"localaiserver/internal/management"
	"localaiserver/internal/store"
)

const (
	hubCommit = "0123456789abcdef0123456789abcdef01234567"
	hubSHA    = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
)

// fakeHub answers like the Hugging Face model API for the repository acme/Tiny-GGUF.
func fakeHub(t *testing.T) *httptest.Server { return fakeHubLicense(t, "apache-2.0") }

// fakeHubLicense is fakeHub with the licence of the model card ("" = none named).
func fakeHubLicense(t *testing.T, license string) *httptest.Server {
	t.Helper()
	card := map[string]any{}
	if license != "" {
		card["license"] = license
	}
	file := func(name, sha string) map[string]any {
		return map[string]any{"rfilename": name, "size": 4096, "lfs": map[string]any{"sha256": sha, "size": 4096}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/models/acme/Tiny-GGUF") {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": hubCommit, "gated": false, "cardData": card,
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

func approveBody(license bool) string {
	return `{"ref":"hf.co/acme/Tiny-GGUF:Q4_0","commit":"` + hubCommit + `","approve_sha256":"` + hubSHA +
		`","accept_unknown_license":` + map[bool]string{true: "true", false: "false"}[license] + `}`
}

func TestHubUnknownLicenseNeedsOwnConfirmation(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	control.SetHubBaseForTest(f.control, fakeHubLicense(t, "").URL)
	status, data := f.admin("POST", "/admin/hub/approve", approveBody(false))
	if status != 409 || !strings.Contains(string(data), "hub_license_unconfirmed") {
		t.Fatalf("without confirmation: %d %s", status, data)
	}
	if _, ok := catalog.Lookup("tiny-gguf-q4_0"); ok {
		t.Fatal("unconfirmed approval changed the catalog")
	}
	if status, data = f.admin("POST", "/admin/hub/approve", approveBody(true)); status != 201 {
		t.Fatalf("confirmed: %d %s", status, data)
	}
}

func TestHubPrivateRepositoryHasItsOwnError(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	control.SetHubBaseForTest(f.control, srv.URL)
	status, data := f.admin("POST", "/admin/hub/resolve", `{"ref":"acme/Tiny-GGUF:Q4_0"}`)
	if status != 422 || !strings.Contains(string(data), "hub_private") {
		t.Fatalf("%d %s", status, data)
	}
}

func TestHubQuantMismatchWithExplicitFile(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	control.SetHubBaseForTest(f.control, fakeHub(t).URL)
	status, data := f.admin("POST", "/admin/hub/resolve", `{"ref":"acme/Tiny-GGUF:Q4_0","file":"Tiny-Q8_0.gguf"}`)
	if status != 422 || !strings.Contains(string(data), "hub_quant_mismatch") {
		t.Fatalf("%d %s", status, data)
	}
}

func TestHubRemoveNeedsUnusedModel(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	control.SetHubBaseForTest(f.control, fakeHub(t).URL)
	if status, data := f.admin("POST", "/admin/hub/approve", approveBody(false)); status != 201 {
		t.Fatalf("approve: %d %s", status, data)
	}
	const alias = "tiny-gguf-q4_0"
	if status, _ := f.admin("DELETE", "/admin/hub/"+catalog.DefaultAlias, ""); status != 404 {
		t.Fatalf("catalog model removable: %d", status)
	}
	f.enrollOutbound("hub-node", alias)
	status, data := f.admin("DELETE", "/admin/hub/"+alias, "")
	if status != 409 || !strings.Contains(string(data), "hub_model_in_use") || !strings.Contains(string(data), "hub-node") {
		t.Fatalf("in use: %d %s", status, data)
	}
	if status, _ = f.admin("POST", "/admin/nodes/hub-node/revoke", ""); status != 200 && status != 204 {
		t.Fatalf("revoke: %d", status)
	}
	if status, data = f.admin("DELETE", "/admin/hub/"+alias, ""); status != 200 {
		t.Fatalf("remove: %d %s", status, data)
	}
	if _, ok := catalog.Lookup(alias); ok {
		t.Fatal("entry still in catalog")
	}
	if control.PinnedForTest(f.control, alias) {
		t.Fatal("pin survived")
	}
	_, data = f.admin("GET", "/admin/audit", "")
	if !strings.Contains(string(data), "model.hub_removed") {
		t.Fatalf("no audit: %s", data)
	}
	// The same file can be approved again afterwards.
	if status, data = f.admin("POST", "/admin/hub/approve", approveBody(false)); status != 201 {
		t.Fatalf("re-approve: %d %s", status, data)
	}
}

func TestHubConcurrentApprovalsAreHarmless(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	control.SetHubBaseForTest(f.control, fakeHub(t).URL)
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = f.admin("POST", "/admin/hub/approve", approveBody(false))
		}()
	}
	wg.Wait()
	for _, c := range codes {
		if c != 201 {
			t.Fatalf("codes %v", codes)
		}
	}
	if countHub() != 1 {
		t.Fatalf("hub entries: %d", countHub())
	}
}

func countHub() (n int) {
	for _, p := range catalog.List() {
		if p.Source == catalog.HubSource {
			n++
		}
	}
	return n
}

func TestHubModelsAreNotOfferedToServersThatRefuseThem(t *testing.T) {
	defer catalog.SetHub(nil)
	f := adminFixture(t)
	control.SetHubBaseForTest(f.control, fakeHub(t).URL)
	if status, data := f.admin("POST", "/admin/hub/approve", approveBody(false)); status != 201 {
		t.Fatalf("approve: %d %s", status, data)
	}
	f.enrollOutbound("closed-node", "tiny-gguf-q4_0")
	control.SetReportForTest(f.control, "closed-node", management.Report{NoHubModels: true, SlotGrants: true})
	status, data := f.admin("POST", "/admin/nodes/closed-node/action", `{"action":"download"}`)
	if status != 409 || !strings.Contains(string(data), "hub_models_disabled") {
		t.Fatalf("plan: %d %s", status, data)
	}
}

func TestStoreRefusesAnotherPinUnderTheSameAlias(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	m := management.Model{
		ID: "tiny-q4_0", Repository: "acme/Tiny", Filename: "Tiny-Q4_0.gguf", Commit: hubCommit, SHA256: hubSHA, Size: 1, Hub: true,
	}
	if err = st.AddHubModel(ctx, m, "{}"); err != nil {
		t.Fatal(err)
	}
	if err = st.AddHubModel(ctx, m, "{}"); err != nil {
		t.Fatalf("identical entry: %v", err)
	}
	other := m
	other.SHA256 = strings.Repeat("a", 64)
	if err = st.AddHubModel(ctx, other, "{}"); !errors.Is(err, store.ErrHubAliasTaken) {
		t.Fatalf("other pin: %v", err)
	}
	// An old non-library pin of the alias must not be kept under the new name.
	old := management.Model{ID: "pinned-before", Repository: "a/b", Filename: "x.gguf", Commit: hubCommit, SHA256: hubSHA, Size: 1}
	if _, err = st.PinModel(ctx, old); err != nil {
		t.Fatal(err)
	}
	fresh := m
	fresh.ID = "pinned-before"
	if err = st.AddHubModel(ctx, fresh, "{}"); !errors.Is(err, store.ErrHubAliasTaken) {
		t.Fatalf("stale pin: %v", err)
	}
	if got, _ := st.PinnedModel(ctx, "pinned-before"); got != old {
		t.Fatalf("pin changed: %+v", got)
	}
}
