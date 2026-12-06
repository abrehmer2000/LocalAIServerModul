package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/management"
)

// copyFixture is a manager with an operator file and the plan that approves it.
func copyFixture(t *testing.T) (m *ModelManager, p management.Plan, original, dest string) {
	t.Helper()
	body := []byte("copy lifecycle fixture, not model weights")
	sum := sha256.Sum256(body)
	root := t.TempDir()
	original = filepath.Join(root, "operator.gguf")
	if err := os.WriteFile(original, body, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "models")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m = NewModelManager(dir, "", "http://127.0.0.1:8082", catalog.DefaultAlias, 1,
		withPolicy(func(p *policy) { p.DownloadStall = 2 * time.Second })) // slow CI disks (Windows virus scan) pause longer than 100 ms
	t.Cleanup(m.Close)
	m.ExistingModel = original
	m.modelCheck = func(string) error { return nil }
	m.report.Generation = "g"
	spec := management.Model{ID: catalog.DefaultAlias, Repository: catalog.Default().Repository, Filename: catalog.Default().Filename,
		Commit: strings.Repeat("a", 40), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
	return m, management.Plan{Generation: "g", Action: "download", Model: spec}, original, filepath.Join(dir, spec.SHA256+".gguf")
}

func TestVerifiedCopyNeedsNoOriginalAndTornCopyIsRedone(t *testing.T) {
	m, p, original, dest := copyFixture(t)
	if !m.copyLocal(context.Background(), p, dest) {
		t.Fatal(m.Report())
	}
	if _, err := os.Stat(dest + ".ok"); err != nil {
		t.Fatal("no verified marker")
	}
	body, _ := os.ReadFile(original)
	// Original gone: the marked copy is still accepted and reported as verified.
	os.Remove(original)
	if !m.copyLocal(context.Background(), p, dest) {
		t.Fatal("verified copy refused after the original was deleted")
	}
	var r management.Report
	overlayAfterProbe(&m.local, original, &r)
	if !r.LocalCopyVerified || r.LocalError != "" || r.LocalSHA256 != p.Model.SHA256 {
		t.Fatalf("report %+v", r)
	}
	// Same size, other content (torn write): marker no longer matches, hash fails, the copy is removed and redone.
	torn := bytes.Repeat([]byte("x"), len(body))
	if err := os.WriteFile(dest, torn, 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(dest, later, later)
	if m.copyLocal(context.Background(), p, dest) {
		t.Fatal("torn copy accepted")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("torn copy kept")
	}
	os.WriteFile(original, body, 0o600)
	if !m.copyLocal(context.Background(), p, dest) {
		t.Fatal(m.Report())
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, body) {
		t.Fatal("redone copy differs")
	}
}

func TestUnmarkedCompleteCopyIsRehashed(t *testing.T) {
	m, p, original, dest := copyFixture(t)
	body, _ := os.ReadFile(original)
	os.WriteFile(dest, body, 0o600)
	os.Remove(original)
	if !m.copyLocal(context.Background(), p, dest) || !verifiedCopy(dest, p.Model.Size) {
		t.Fatal("complete copy without marker not accepted and marked")
	}
}

// blockingSource never delivers data after open, like a hung network share.
type blockingSource struct {
	*os.File
	release chan struct{}
}

func (b blockingSource) Read([]byte) (int, error) { <-b.release; return 0, os.ErrClosed }

func blockOpen(m *ModelManager, release chan struct{}) {
	m.openSource = func(path string) (source, error) {
		f, err := os.Open(path)
		return blockingSource{f, release}, err
	}
}

func TestCopyStallFailsWithClearCodeAndLeavesNoPart(t *testing.T) {
	m, p, _, dest := copyFixture(t)
	m.policy.DownloadStall = 100 * time.Millisecond
	release := make(chan struct{})
	blockOpen(m, release)
	if m.copyLocal(context.Background(), p, dest) {
		t.Fatal("stalled copy succeeded")
	}
	if r := m.Report(); r.State != management.StateError || r.Error != management.ErrLocalCopyStalled {
		t.Fatalf("report %+v", r)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if parts, _ := filepath.Glob(filepath.Join(m.dir, "local-*.part")); len(parts) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("abandoned copy left its temporary file")
}

func TestCancelledCopyReportsNoFailure(t *testing.T) {
	m, p, _, dest := copyFixture(t)
	m.policy.DownloadStall = time.Minute
	release := make(chan struct{})
	defer close(release)
	blockOpen(m, release)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	if m.copyLocal(ctx, p, dest) {
		t.Fatal("cancelled copy succeeded")
	}
	if r := m.Report(); r.Error != "" || r.State != management.StateCopying {
		t.Fatalf("cancel reported as %+v", r)
	}
}

func TestRenameFailureIsCopyFailedNotDiskFull(t *testing.T) {
	m, p, _, dest := copyFixture(t)
	if err := os.MkdirAll(filepath.Join(dest, "blocker"), 0o700); err != nil { // rename onto a non-empty directory fails
		t.Fatal(err)
	}
	if m.copyLocal(context.Background(), p, dest) {
		t.Fatal("copy succeeded")
	}
	if r := m.Report(); r.Error != management.ErrLocalCopyFailed {
		t.Fatalf("report %+v", r)
	}
}

func TestCopyingIsAValidReportState(t *testing.T) {
	if !management.ValidState(management.StateCopying) {
		t.Fatal("copying is not a valid report state")
	}
}

func TestStartupCleanupAndGarbageCollection(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	old := time.Now().Add(-30 * 24 * time.Hour)
	touch := func(name string, mtime time.Time) string {
		path := filepath.Join(m.dir, name)
		os.WriteFile(path, []byte("x"), 0o600)
		os.Chtimes(path, mtime, mtime)
		return path
	}
	sha := func(c string) string { return strings.Repeat(c, 64) }
	copyPart, staleDownload := touch("local-123.part", time.Now()), touch(sha("b")+".gguf.part", old)
	freshDownload := touch(sha("c")+".gguf.part", time.Now())
	orphan, orphanMM, orphanOK := touch(sha("d")+".gguf", old), touch(sha("d")+".mmproj.gguf", old), touch(sha("d")+".gguf.ok", old)
	previous := touch(sha("e")+".gguf", old)
	recent, other := touch(sha("1")+".gguf", time.Now()), touch("notes.txt", old)

	m.store.cleanup()
	for _, gone := range []string{copyPart, staleDownload} {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("%s survived cleanup", gone)
		}
	}
	if _, err := os.Stat(freshDownload); err != nil {
		t.Error("resumable download remainder removed")
	}
	m.store.noteUsed(m, sha("e"))
	current := touch(sha("f")+".gguf", old)
	m.store.noteUsed(m, sha("f"))
	for _, gone := range []string{orphan, orphanMM, orphanOK} {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("%s not collected", gone)
		}
	}
	for _, kept := range []string{previous, current, recent, other} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s wrongly removed", kept)
		}
	}
	m.store.noteUsed(m, sha("1")) // e drops out, f stays as the rollback target
	if _, err := os.Stat(previous); err == nil {
		t.Error("model older than the previous one kept")
	}
	if _, err := os.Stat(current); err != nil {
		t.Error("previous model removed")
	}
}

func TestCollectionWaitsForOtherSlots(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	other := NewModelManager(m.dir, "", "http://127.0.0.1:8083", "embedding", 1)
	defer other.Close()
	other.slot = 1
	sha := strings.Repeat("a", 64)
	path := filepath.Join(m.dir, sha+".gguf")
	os.WriteFile(path, []byte("x"), 0o600)
	old := time.Now().Add(-30 * 24 * time.Hour)
	os.Chtimes(path, old, old)
	m.store.noteUsed(m, strings.Repeat("b", 64))
	if _, err := os.Stat(path); err != nil {
		t.Fatal("collected before the other slot recorded its model")
	}
	other.store.noteUsed(other, sha)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("model of another slot collected")
	}
}

func TestSpaceLeftCountsMarginAndOtherTransfers(t *testing.T) {
	m, _, _, _ := copyFixture(t)
	other := NewModelManager(m.dir, "", "http://127.0.0.1:8083", "other", 1)
	defer other.Close()
	free, err := freeSpace(m.dir)
	if err != nil {
		t.Skip(err)
	}
	const slack = 64 << 20 // free space moves a little while the test runs
	base, _ := m.spaceLeft()
	if base > free-spaceMargin+slack {
		t.Fatalf("margin not subtracted: %d of %d", base, free)
	}
	m.store.setInflight(other, 1<<30)
	after, _ := m.spaceLeft()
	if base-after < (1<<30)-slack {
		t.Fatalf("running transfer of another slot not counted: %d -> %d", base, after)
	}
	m.store.setInflight(m, 1<<40) // its own bytes are not counted twice
	if own, _ := m.spaceLeft(); own+slack < after {
		t.Fatalf("own transfer counted: %d", own)
	}
}

func TestOverlayCachesOriginalAndNoticesItsDeletion(t *testing.T) {
	_, _, original, _ := copyFixture(t)
	os.WriteFile(original, append([]byte("GGUF"), make([]byte, 32)...), 0o600)
	var l localFile
	defer l.stop()
	var r management.Report
	overlayAfterProbe(&l, original, &r)
	if r.LocalName == "" || r.LocalError == management.ErrLocalUnusable {
		t.Fatalf("%+v", r)
	}
	os.Remove(original) // within probeTTL the cached look is used: the heartbeat does not touch the path again
	r = management.Report{}
	l.overlay(original, &r)
	if r.LocalName == "" || r.LocalError == management.ErrLocalUnusable {
		t.Fatalf("original opened again: %+v", r)
	}
	l.pmu.Lock()
	l.pc.at = time.Now().Add(-time.Hour)
	l.pmu.Unlock()
	l.overlay(original, &r) // answers from the cache and starts the background refresh
	time.Sleep(100 * time.Millisecond)
	r = management.Report{}
	l.overlay(original, &r)
	if r.LocalError != management.ErrLocalUnusable {
		t.Fatalf("deleted original not noticed: %+v", r)
	}
}
