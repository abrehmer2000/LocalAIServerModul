package wizard

import (
	"context"
	"sync"

	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/webui"
)

type uninstallStage int

const (
	confirming uninstallStage = iota
	removing
	removed
	removeFailed
)

// OptionRemoveData is the checkbox for deleting the user's data as well.
const OptionRemoveData = "remove_data"

// Uninstall is the uninstaller dialogue. The user's data is kept unless the
// user ticks the checkbox; the default is the safe choice.
type Uninstall struct {
	tracker *progress.Tracker

	confirmed *signal
	done      *signal

	mu         sync.Mutex
	stage      uninstallStage
	removeData bool
}

// NewUninstall creates the dialogue.
func NewUninstall(tracker *progress.Tracker) *Uninstall {
	return &Uninstall{tracker: tracker, confirmed: newSignal(), done: newSignal()}
}

// Done is closed when the user closes the dialogue.
func (w *Uninstall) Done() <-chan struct{} { return w.done.fired() }

// Run waits for confirmation (unless waitForUser is false, in which case
// removeData decides) and removes KI-Basis.
func (w *Uninstall) Run(ctx context.Context, remove func(ctx context.Context, removeData bool) error,
	waitForUser, removeData bool) error {
	if waitForUser {
		select {
		case <-w.confirmed.fired():
		case <-w.done.fired():
			return ErrCancelled
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	w.mu.Lock()
	if waitForUser {
		removeData = w.removeData
	}
	w.removeData, w.stage = removeData, removing
	w.mu.Unlock()

	err := remove(ctx, removeData)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		w.stage = removeFailed
		return err
	}
	w.stage = removed
	return nil
}

// Act handles "uninstall" (with the remove_data option) and "quit".
func (w *Uninstall) Act(action string, input webui.Input) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case action == "uninstall" && w.stage == confirming && !w.confirmed.hasFired():
		w.removeData = input.Options[OptionRemoveData]
		w.confirmed.fire()
	case action == "quit" && w.stage != removing:
		w.done.fire()
	default:
		return webui.ErrUnavailable
	}
	return nil
}

// View describes the current state.
func (w *Uninstall) View() webui.View {
	w.mu.Lock()
	defer w.mu.Unlock()
	v := webui.View{}
	if w.done.hasFired() {
		v.Title, v.Summary, v.Ended = "Beendet", "Dieses Browserfenster kann jetzt geschlossen werden.", true
		return v
	}
	if w.stage != confirming {
		v.Steps = w.tracker.Snapshot().Steps
	}
	switch w.stage {
	case confirming:
		v.Title = "KI-Basis deinstallieren"
		v.Summary = "Programme, Verknüpfungen und Arbeitsdateien werden entfernt. Deine Daten bleiben erhalten, " +
			"außer du wählst unten etwas anderes."
		v.Options = []webui.Option{{ID: OptionRemoveData, Label: "Auch meine Daten löschen (Zugangsschlüssel, Audit-Protokoll, heruntergeladene Modelle)"}}
		v.Actions = []webui.Action{{ID: "uninstall", Label: "Deinstallieren", Primary: true}, {ID: "quit", Label: "Abbrechen"}}
	case removing:
		v.Title, v.Summary, v.Busy = "KI-Basis wird entfernt", "Einen Moment bitte.", true
	case removed:
		v.Title = "KI-Basis wurde entfernt"
		v.Summary = "Deine Daten sind erhalten und werden bei einer erneuten Installation wieder verwendet."
		if w.removeData {
			v.Summary = "Auch deine Daten wurden gelöscht."
		}
		v.Actions = []webui.Action{{ID: "quit", Label: "Schließen", Primary: true}}
	case removeFailed:
		v.Title = "Deinstallation nicht vollständig"
		v.Summary = "Bitte KI-Basis beenden und die Deinstallation erneut starten. Details stehen unten."
		v.Actions = []webui.Action{{ID: "quit", Label: "Schließen"}}
	}
	return v
}
