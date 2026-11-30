package wizard

import (
	"context"
	"sync"

	"localaiserver/installer/internal/hardware"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/webui"
)

type installStage int

const (
	preparing installStage = iota
	readyToInstall
	installing
	installed
	installFailed
)

// Install is the installer dialogue: preparation runs on its own, then the
// user sees the hardware assessment and confirms, then the installation runs.
type Install struct {
	tracker     *progress.Tracker
	whereToFind string       // where KI-Basis appears once installed
	launch      func() error // opens the installed KI-Basis

	confirmed *signal
	done      *signal

	mu         sync.Mutex
	stage      installStage
	assessment hardware.Assessment
	launchErr  error
}

// NewInstall creates the dialogue. tracker holds all steps of preparation
// and installation; whereToFind tells the user where to find KI-Basis.
func NewInstall(tracker *progress.Tracker, whereToFind string, launch func() error) *Install {
	return &Install{tracker: tracker, whereToFind: whereToFind, launch: launch, confirmed: newSignal(), done: newSignal()}
}

// Done is closed when the user closes the dialogue.
func (w *Install) Done() <-chan struct{} { return w.done.fired() }

// Run prepares, waits for the user's go-ahead (unless waitForUser is false)
// and installs. It returns when the installation finished or failed; the
// dialogue stays open afterwards until Done.
func (w *Install) Run(ctx context.Context, prepare func(context.Context) (hardware.Assessment, error),
	install func(context.Context) error, waitForUser bool) error {
	assessment, err := prepare(ctx)
	if err != nil {
		w.setStage(installFailed)
		return err
	}
	w.mu.Lock()
	w.assessment, w.stage = assessment, readyToInstall
	w.mu.Unlock()

	if waitForUser {
		select {
		case <-w.confirmed.fired():
		case <-w.done.fired():
			return ErrCancelled
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	w.setStage(installing)
	if err := install(ctx); err != nil {
		w.setStage(installFailed)
		return err
	}
	w.setStage(installed)
	return nil
}

func (w *Install) setStage(s installStage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stage = s
}

// Act handles "install", "open" and "quit".
func (w *Install) Act(action string, _ map[string]bool) error {
	w.mu.Lock()
	stage := w.stage
	w.mu.Unlock()
	switch {
	case action == "install" && stage == readyToInstall:
		w.confirmed.fire()
	case action == "open" && stage == installed:
		if err := w.launch(); err != nil {
			w.mu.Lock()
			w.launchErr = err
			w.mu.Unlock()
			return err
		}
		w.done.fire()
	case action == "quit" && stage != preparing && stage != installing:
		w.done.fire()
	default:
		return webui.ErrUnavailable
	}
	return nil
}

// View describes the current state.
func (w *Install) View() webui.View {
	w.mu.Lock()
	defer w.mu.Unlock()
	v := webui.View{Steps: w.tracker.Snapshot().Steps}
	if w.done.hasFired() {
		v.Title, v.Summary, v.Ended = "Installer beendet", "Dieses Browserfenster kann jetzt geschlossen werden.", true
		return v
	}
	switch w.stage {
	case preparing:
		v.Title = "KI-Basis wird vorbereitet"
		v.Summary = "Die Programme werden aus dem heruntergeladenen Quellcode gebaut und der Rechner wird geprüft. " +
			"Beim ersten Mal dauert das einige Minuten."
		v.Busy = true
	case readyToInstall:
		v.Title = "Bereit zur Installation"
		v.Summary = suitability(w.assessment.Level) + " Als Nächstes werden die KI-Laufzeit (llama.cpp) geladen " +
			"und Zentrale und KI-Server auf diesem Rechner eingerichtet – ohne Administratorrechte."
		v.Findings = findings(w.assessment)
		v.Actions = []webui.Action{{ID: "install", Label: "Jetzt installieren", Primary: true}, {ID: "quit", Label: "Abbrechen"}}
	case installing:
		v.Title = "KI-Basis wird installiert"
		v.Summary = "Die KI-Laufzeit wird geladen und geprüft, danach werden Zentrale und KI-Server eingerichtet " +
			"und verbunden."
		v.Findings = findings(w.assessment)
		v.Busy = true
	case installed:
		v.Title = "KI-Basis ist installiert"
		v.Summary = "Zentrale und KI-Server laufen und starten ab jetzt automatisch bei der Anmeldung. " +
			"Als Nächstes in der Zentrale das Modell laden. " + w.whereToFind
		if w.launchErr != nil {
			v.Summary += " KI-Basis konnte nicht automatisch geöffnet werden: " + w.launchErr.Error()
		}
		v.Actions = []webui.Action{{ID: "open", Label: "KI-Basis öffnen", Primary: true}, {ID: "quit", Label: "Installer schließen"}}
	case installFailed:
		v.Title = "Installation nicht abgeschlossen"
		v.Summary = "Bitte die Internetverbindung prüfen und die Startdatei erneut öffnen. " +
			"Eine vorherige Installation bleibt dabei erhalten. Bleibt der Fehler, die technischen Details an den Support senden."
		v.Actions = []webui.Action{{ID: "quit", Label: "Installer schließen"}}
	}
	return v
}

func suitability(level hardware.Level) string {
	switch level {
	case hardware.Good:
		return "Dieser Rechner ist gut geeignet."
	case hardware.Limited:
		return "Dieser Rechner ist geeignet, mit den unten genannten Einschränkungen."
	default:
		return "Für das Standardmodell reicht dieser Rechner nicht aus. Die Installation ist trotzdem möglich, " +
			"zum Beispiel um von hier aus andere Server zu verwalten."
	}
}

func findings(a hardware.Assessment) []webui.Finding {
	out := make([]webui.Finding, len(a.Findings))
	for i, f := range a.Findings {
		out[i] = webui.Finding{Topic: f.Topic, Level: string(f.Level), Text: f.Text}
	}
	return out
}
