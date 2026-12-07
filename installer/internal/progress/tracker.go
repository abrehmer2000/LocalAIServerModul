// Package progress records the state of a fixed list of installation steps.
// One goroutine reports progress while others (the web interface, the
// console) read consistent snapshots.
package progress

import (
	"fmt"
	"sync"
)

// Status is the state of one step.
type Status string

const (
	Pending   Status = "pending"
	Running   Status = "running"
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
	Skipped   Status = "skipped" // does not apply, e.g. to the chosen role
)

// Phase summarises all steps.
type Phase string

const (
	InProgress Phase = "in_progress" // at least one step has not finished
	Completed  Phase = "completed"   // every step succeeded
	Aborted    Phase = "aborted"     // a step failed
)

// Step is one unit of visible work.
type Step struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status Status `json:"status"`
	Note   string `json:"note,omitempty"`   // short live information, e.g. download progress
	Detail string `json:"detail,omitempty"` // diagnostic text after a failure
}

// Snapshot is a consistent copy of all steps.
type Snapshot struct {
	Phase Phase  `json:"phase"`
	Steps []Step `json:"steps"`
}

// Tracker is safe for concurrent use.
type Tracker struct {
	mu    sync.Mutex
	steps []Step
}

// New creates a tracker whose steps all start as Pending. IDs must be unique.
func New(steps []Step) *Tracker {
	t := &Tracker{steps: make([]Step, len(steps))}
	seen := make(map[string]bool, len(steps))
	for i, s := range steps {
		if seen[s.ID] {
			panic(fmt.Sprintf("progress: duplicate step %q", s.ID))
		}
		seen[s.ID] = true
		t.steps[i] = Step{ID: s.ID, Title: s.Title, Status: Pending}
	}
	return t
}

// Start marks a step as running and clears an earlier note.
func (t *Tracker) Start(id string) {
	t.update(id, func(s *Step) { s.Status, s.Note, s.Detail = Running, "", "" })
}

// Note sets short live information for a step, such as download progress.
// It stays visible after the step succeeded (e.g. the installed version).
func (t *Tracker) Note(id, note string) {
	t.update(id, func(s *Step) { s.Note = note })
}

// Succeed marks a step as finished.
func (t *Tracker) Succeed(id string) {
	t.update(id, func(s *Step) { s.Status = Succeeded })
}

// Skip marks a step that does not apply; note says why.
func (t *Tracker) Skip(id, note string) {
	t.update(id, func(s *Step) { s.Status, s.Note = Skipped, note })
}

// Fail marks a step as failed and keeps detail for diagnosis.
func (t *Tracker) Fail(id, detail string) {
	t.update(id, func(s *Step) { s.Status, s.Detail = Failed, detail })
}

// Snapshot returns a copy that later updates do not change.
func (t *Tracker) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	steps := append([]Step(nil), t.steps...)
	return Snapshot{Phase: phaseOf(steps), Steps: steps}
}

func (t *Tracker) update(id string, change func(*Step)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.steps {
		if t.steps[i].ID == id {
			change(&t.steps[i])
			return
		}
	}
	// Reporting an unknown step is a programming error, not a runtime condition.
	panic(fmt.Sprintf("progress: unknown step %q", id))
}

func phaseOf(steps []Step) Phase {
	phase := Completed
	for _, s := range steps {
		switch s.Status {
		case Failed:
			return Aborted
		case Pending, Running:
			phase = InProgress
		}
	}
	return phase
}
