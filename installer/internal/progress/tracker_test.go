package progress

import (
	"sync"
	"testing"
)

func twoSteps() *Tracker {
	return New([]Step{{ID: "a", Title: "A"}, {ID: "b", Title: "B"}})
}

func TestPhaseFollowsSteps(t *testing.T) {
	tr := twoSteps()
	if got := tr.Snapshot().Phase; got != InProgress {
		t.Fatalf("initial phase %s", got)
	}
	tr.Start("a")
	tr.Succeed("a")
	if got := tr.Snapshot().Phase; got != InProgress {
		t.Fatalf("phase with pending step %s", got)
	}
	tr.Succeed("b")
	if got := tr.Snapshot().Phase; got != Completed {
		t.Fatalf("phase after all steps %s", got)
	}
}

func TestFailureAbortsAndKeepsDetail(t *testing.T) {
	tr := twoSteps()
	tr.Fail("a", "compiler said no")
	s := tr.Snapshot()
	if s.Phase != Aborted {
		t.Fatalf("phase %s, want aborted", s.Phase)
	}
	if s.Steps[0].Detail != "compiler said no" {
		t.Fatalf("detail %q", s.Steps[0].Detail)
	}
}

func TestSnapshotIsACopy(t *testing.T) {
	tr := twoSteps()
	s := tr.Snapshot()
	tr.Start("a")
	if s.Steps[0].Status != Pending {
		t.Fatal("snapshot changed after a later update")
	}
}

func TestProgrammingErrorsPanic(t *testing.T) {
	assertPanics(t, "unknown step", func() { twoSteps().Start("missing") })
	assertPanics(t, "duplicate step", func() { New([]Step{{ID: "a"}, {ID: "a"}}) })
}

func assertPanics(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", name)
		}
	}()
	f()
}

func TestConcurrentUse(t *testing.T) {
	tr := twoSteps()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() { defer wg.Done(); tr.Start("a"); tr.Succeed("a") }()
		go func() { defer wg.Done(); _ = tr.Snapshot() }()
	}
	wg.Wait()
}

func TestNoteSurvivesSuccessAndIsClearedOnRestart(t *testing.T) {
	tr := twoSteps()
	tr.Start("a")
	tr.Note("a", "12 von 24 MB")
	tr.Succeed("a")
	if got := tr.Snapshot().Steps[0].Note; got != "12 von 24 MB" {
		t.Fatalf("note after success %q", got)
	}
	tr.Start("a")
	if got := tr.Snapshot().Steps[0].Note; got != "" {
		t.Fatalf("note after restart %q", got)
	}
}

func TestSkippedStepsCountAsDone(t *testing.T) {
	tr := twoSteps()
	tr.Succeed("a")
	tr.Skip("b", "nur für „Alles auf diesem Rechner“")
	s := tr.Snapshot()
	if s.Phase != Completed || s.Steps[1].Status != Skipped || s.Steps[1].Note == "" {
		t.Fatalf("snapshot %+v", s)
	}
}
