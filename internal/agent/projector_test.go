package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/management"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// projectorFixture registers a catalog entry with a pinned projector and serves model and projector from httptest.
// projectorPin is the SHA-256 the catalog claims for the served projector bytes.
func projectorFixture(t *testing.T, model, proj []byte, projectorPin string) (*ModelManager, management.Plan) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := model
		if strings.HasSuffix(r.URL.Path, "mmproj-F16.gguf") {
			body = proj
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r2 := r.Clone(r.Context())
		r2.URL.Scheme, r2.URL.Host = "http", strings.TrimPrefix(srv.URL, "http://")
		return http.DefaultTransport.RoundTrip(r2)
	})}
	entry := []catalog.Profile{{
		Name: "Bildtest", Alias: "vision-test", Class: catalog.ClassStandard, Repository: "test/vision",
		Filename: "model.gguf", License: "test",
		MMProj: &catalog.Projector{Filename: "mmproj-F16.gguf", SHA256: projectorPin, Size: int64(len(proj))},
	}}
	file := filepath.Join(t.TempDir(), "catalog.json")
	raw, _ := json.Marshal(entry)
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := catalog.LoadLocal(file); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = catalog.LoadLocal(filepath.Join(t.TempDir(), "none.json")) })
	spec := management.Model{
		ID: "vision-test", Repository: "test/vision", Filename: "model.gguf",
		Commit: strings.Repeat("b", 40), SHA256: sum(model), Size: int64(len(model)),
	}
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", spec.ID, 1, withClient(client))
	m.report.Generation = "v"
	return m, management.Plan{Generation: "v", Action: "download", Model: spec}
}

func TestCatalogDownloadFetchesProjectorNextToModel(t *testing.T) {
	model, proj := []byte("tiny model fixture"), []byte("tiny projector fixture")
	m, p := projectorFixture(t, model, proj, sum(proj))
	m.execute(context.Background(), p)
	r := m.Report()
	if r.State != management.StateDownloaded || r.VisionNote != "" {
		t.Fatalf("%+v", r)
	}
	path := filepath.Join(m.dir, p.Model.SHA256+".gguf")
	if got := findMMProj(path); got != strings.TrimSuffix(path, ".gguf")+".mmproj.gguf" {
		t.Fatalf("projector not found: %q", got)
	}
}

func TestProjectorChecksumMismatchKeepsModelWithoutVision(t *testing.T) {
	model, proj := []byte("tiny model fixture"), []byte("tiny projector fixture")
	m, p := projectorFixture(t, model, proj, strings.Repeat("0", 64))
	m.execute(context.Background(), p)
	r := m.Report()
	if r.State != management.StateDownloaded || r.Error != "" || r.VisionNote != management.VisionNoteFailed {
		t.Fatalf("%+v", r)
	}
	path := filepath.Join(m.dir, p.Model.SHA256+".gguf")
	if _, err := os.Stat(path); err != nil {
		t.Fatal("model lost:", err)
	}
	if findMMProj(path) != "" {
		t.Fatal("unverified projector activated")
	}
	if left, _ := filepath.Glob(filepath.Join(m.dir, "*.mmproj.gguf*")); len(left) != 0 {
		t.Fatalf("leftovers %v", left)
	}
}
