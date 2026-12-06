package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/management"
)

func hashOf(c string) string { return strings.Repeat(c, 64) }

// oldModel writes a model file old enough for the cleanup and returns its path.
func oldModel(t *testing.T, dir, sha string) string {
	t.Helper()
	path := filepath.Join(dir, sha+".gguf")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	_ = os.Chtimes(path, old, old)
	return path
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// slotManager is a manager for slot k in the folder of m.
func storeSlotManager(t *testing.T, m *ModelManager, k int) *ModelManager {
	t.Helper()
	o := NewModelManager(m.dir, "", "http://127.0.0.1:8083", "other", 1)
	o.slot = k
	t.Cleanup(o.Close)
	return o
}

func TestSlotWithoutPlanDoesNotBlockCleanup(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	other := storeSlotManager(t, m, 1)
	orphan := oldModel(t, m.dir, hashOf("d"))
	m.store.noteUsed(m, hashOf("a"))
	if !exists(orphan) {
		t.Fatal("collected before the other slot said what it needs")
	}
	other.Apply(context.Background(), nil) // the central has no plan for it
	if exists(orphan) {
		t.Fatal("a slot without plan holds back the cleanup")
	}
}

func TestStopPlanAndFailedPrepareCountAsReady(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	other := storeSlotManager(t, m, 1)
	orphan := oldModel(t, m.dir, hashOf("d"))
	m.store.noteUsed(m, hashOf("a"))
	other.report.Generation = "s"
	other.execute(context.Background(), management.Plan{Generation: "s", Action: "stop"})
	if exists(orphan) {
		t.Fatal("a stopped slot holds back the cleanup")
	}
	third := storeSlotManager(t, m, 2)
	orphan = oldModel(t, m.dir, hashOf("e"))
	third.report.Generation = "bad"
	third.execute(context.Background(), management.Plan{Generation: "bad", Action: "start"}) // invalid model
	if exists(orphan) {
		t.Fatal("a failed slot holds back the cleanup")
	}
}

func TestRemovedSlotsModelsAreCollected(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	a, b := oldModel(t, m.dir, hashOf("a")), oldModel(t, m.dir, hashOf("b"))
	keep := map[int][2]string{2: {hashOf("a"), hashOf("b")}}
	data, _ := json.Marshal(keep)
	if err := os.WriteFile(m.store.keepPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	current := oldModel(t, m.dir, hashOf("c"))
	m.store.noteUsed(m, hashOf("c"))
	if !exists(a) || !exists(b) {
		t.Fatal("models of an existing slot collected")
	}
	m.store.retainSlots([]int{0}) // slot 2 was removed
	if exists(a) || exists(b) || !exists(current) {
		t.Fatal("models of the removed slot not freed")
	}
	got, _ := m.store.readKeep()
	if _, ok := got[2]; ok {
		t.Fatalf("keep entry of the removed slot stays: %v", got)
	}
}

func TestPreparingModelIsNotCollected(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	other := storeSlotManager(t, m, 1)
	sha := hashOf("d")
	path := oldModel(t, m.dir, sha)
	m.store.beginPreparing(sha) // being hashed for minutes
	m.store.noteUsed(m, hashOf("a"))
	m.store.noteUsed(other, hashOf("b"))
	if !exists(path) {
		t.Fatal("model deleted while it is prepared")
	}
	m.store.endPreparing(sha)
	m.store.noteIdle(m)
	if exists(path) {
		t.Fatal("model not collected after preparation ended")
	}
}

func TestUnreadableKeepSkipsCleanupAndIsKept(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	orphan := oldModel(t, m.dir, hashOf("d"))
	if err := os.WriteFile(m.store.keepPath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.store.noteUsed(m, hashOf("a"))
	if !exists(orphan) {
		t.Fatal("cleanup ran with an unreadable keep.json")
	}
	if b, _ := os.ReadFile(m.store.keepPath()); string(b) != "{broken" {
		t.Fatal("unreadable keep.json overwritten")
	}
}

func TestUnstartedSlotDirectoryBlocksCleanup(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	orphan := oldModel(t, m.dir, hashOf("d"))
	m.store.expect([]int{0, 2}) // slot 2 has an identity on disk but is not registered yet; keep.json is missing
	m.store.noteUsed(m, hashOf("a"))
	if !exists(orphan) {
		t.Fatal("cleanup ran before slot 2 started")
	}
	slot2 := storeSlotManager(t, m, 2)
	slot2.store.noteUsed(slot2, hashOf("b"))
	if exists(orphan) {
		t.Fatal("cleanup still blocked after every slot started")
	}
}

func fixtureSpec(body []byte) management.Model {
	sum := sha256.Sum256(body)
	return management.Model{ID: catalog.DefaultAlias, Repository: catalog.Default().Repository, Filename: catalog.Default().Filename,
		Commit: strings.Repeat("a", 40), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
}

func bodyClient(body []byte, fetches *atomic.Int32) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		fetches.Add(1)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
}

func TestPreDownloadKeepsRunningModel(t *testing.T) {
	body := []byte("pre-download fixture")
	spec := fixtureSpec(body)
	var fetches atomic.Int32
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", spec.ID, 1, withClient(bodyClient(body, &fetches)))
	defer m.Close()
	m.store.noteUsed(m, hashOf("a")) // the running model
	m.report.Generation = "pre"
	m.execute(context.Background(), management.Plan{Generation: "pre", Action: "download", Model: spec})
	if m.Report().State != management.StateDownloaded {
		t.Fatal(m.Report())
	}
	if got, _ := m.store.readKeep(); got[0] != [2]string{hashOf("a"), ""} {
		t.Fatalf("a download rotated the keep entry: %v", got)
	}
	if !exists(filepath.Join(m.dir, spec.SHA256+".gguf")) {
		t.Fatal("pre-downloaded model missing")
	}
}

func TestVerifiedDownloadIsNotRehashed(t *testing.T) {
	body := []byte("marker fixture, not model weights")
	spec := fixtureSpec(body)
	var fetches atomic.Int32
	m := NewModelManager(t.TempDir(), "", "http://127.0.0.1:8082", spec.ID, 1, withClient(bodyClient(body, &fetches)))
	defer m.Close()
	m.report.Generation = "g"
	p := management.Plan{Generation: "g", Action: "download", Model: spec}
	path := filepath.Join(m.dir, spec.SHA256+".gguf")
	if err := m.download(context.Background(), p, path); err != nil || !verifiedCopy(path, spec.Size) {
		t.Fatalf("no marker after the verified download: %v", err)
	}
	// Same size and mtime but other bytes: only a rehash would notice, so passing proves the marker was trusted.
	info, _ := os.Stat(path)
	_ = os.WriteFile(path, bytes.Repeat([]byte("x"), len(body)), 0o600)
	_ = os.Chtimes(path, info.ModTime(), info.ModTime())
	if err := m.download(context.Background(), p, path); err != nil || fetches.Load() != 1 {
		t.Fatalf("trusted file fetched again: %v, %d", err, fetches.Load())
	}
	_ = os.Remove(path + ".ok") // without the marker the file is hashed, found wrong and fetched again
	if err := m.download(context.Background(), p, path); err != nil || fetches.Load() != 2 {
		t.Fatalf("unmarked file not verified: %v, %d", err, fetches.Load())
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) || !verifiedCopy(path, spec.Size) {
		t.Fatal("repaired download not marked")
	}
}

// A fast file must be in the very first report: a report without it made the central refuse the operator's start.
func TestFirstReportCarriesAFastLocalFile(t *testing.T) {
	m, _, original, _ := copyFixture(t)
	_ = os.WriteFile(original, append([]byte("GGUF"), make([]byte, 32)...), 0o600)
	if r := m.Report(); r.LocalName == "" {
		t.Fatalf("first report has no local file: %+v", r)
	}
}

func TestSlotHostPrunesRecordsOfMissingSlots(t *testing.T) {
	dir, models := t.TempDir(), t.TempDir()
	h := NewSlotHost(dir, "http://127.0.0.1:8082", "", models)
	orphan := oldModel(t, models, hashOf("a"))
	data, _ := json.Marshal(map[int][2]string{2: {hashOf("a"), ""}}) // slot 2 has no identity directory any more
	if err := os.WriteFile(filepath.Join(models, "keep.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.pruneModels()
	if exists(orphan) {
		t.Fatal("model of the removed slot kept")
	}
}
