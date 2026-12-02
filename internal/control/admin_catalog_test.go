package control_test

import (
	"context"
	"encoding/json"
	"localaiserver/internal/catalog"
	"localaiserver/internal/control"
	"localaiserver/internal/management"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminActionUsesCatalogLookup(t *testing.T) {
	noLocal := filepath.Join(t.TempDir(), "absent.json") // a missing file means no local entries
	defer catalog.LoadLocal(noLocal)
	file := filepath.Join(t.TempDir(), "catalog.local.json")
	entry := `[{"name":"Beispiel","alias":"beispiel-modell","class":"gross","repository":"beispiel-org/beispiel-modell-GGUF","filename":` +
		`"beispiel-q4.gguf","license":"Apache-2.0"}]`
	if err := os.WriteFile(file, []byte(entry), 0600); err != nil {
		t.Fatal(err)
	}
	f := adminFixture(t)
	f.enrollOutbound("unknown-node", "nicht-im-katalog")
	if status, data := f.admin(
		"POST",
		"/admin/nodes/unknown-node/action",
		`{"action":"start"}`,
	); status != 409 || !strings.Contains(string(data), "model_not_in_catalog") {
		t.Fatalf("unknown alias: %d %s", status, data)
	}
	if err := catalog.LoadLocal(file); err != nil {
		t.Fatal(err)
	}
	restore := control.SetResolverForTest(func(_ context.Context, _ *http.Client, alias string) (management.Model, error) {
		return management.Model{
			ID:         alias,
			Repository: "beispiel-org/beispiel-modell-GGUF",
			Filename:   "beispiel-q4.gguf",
			Commit:     strings.Repeat("b", 40),
			SHA256:     strings.Repeat("a", 64),
			Size:       1 << 30,
		}, nil
	})
	defer restore()
	f.enrollOutbound("local-node", "beispiel-modell")
	if status, data := f.admin("POST", "/admin/nodes/local-node/action", `{"action":"start"}`); status != 202 {
		t.Fatalf("local alias: %d %s", status, data)
	}
	status, data := f.admin("GET", "/admin/overview", "")
	var ov struct {
		Catalog []catalog.Profile `json:"catalog"`
	}
	if status != 200 || json.Unmarshal(
		data,
		&ov,
	) != nil || len(ov.Catalog) != len(catalog.List()) || ov.Catalog[len(ov.Catalog)-1].Alias != "beispiel-modell" {
		t.Fatalf("overview catalog: %d %s", status, data)
	}
}
