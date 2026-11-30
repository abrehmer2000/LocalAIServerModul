package wizard

import (
	"localaiserver/installer/internal/hardware"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/webui"
)

// choiceRole is the ID of the role choice on the page.
const choiceRole = "role"

// View describes the current state.
func (w *Install) View() webui.View {
	w.mu.Lock()
	defer w.mu.Unlock()
	v := webui.View{Steps: w.tracker.Snapshot().Steps}
	if w.done.hasFired() {
		v.Title, v.Summary, v.Ended = "Installer beendet", "Dieses Browserfenster kann jetzt geschlossen werden.", true
		return v
	}
	update := !w.prepared.Installed.IsZero()
	switch w.stage {
	case preparing:
		v.Title = "KI-Basis wird vorbereitet"
		v.Summary = "Die Programme werden aus dem heruntergeladenen Quellcode gebaut und der Rechner wird geprüft. " +
			"Beim ersten Mal dauert das einige Minuten."
		v.Busy = true
	case readyToInstall:
		w.readyView(&v, update)
	case installing:
		v.Title = pick(update, "KI-Basis wird aktualisiert", "KI-Basis wird installiert")
		v.Summary = "Die KI-Laufzeit wird geladen und geprüft, danach wird KI-Basis eingerichtet."
		v.Findings = findings(w.prepared.Assessment)
		v.Busy = true
	case installed:
		v.Title = pick(update, "KI-Basis ist aktualisiert", "KI-Basis ist installiert")
		v.Summary = finishedText(w.role) + " " + w.whereToFind
		if w.launchErr != nil {
			v.Summary += " KI-Basis konnte nicht automatisch geöffnet werden: " + w.launchErr.Error()
		}
		v.Actions = []webui.Action{{ID: "open", Label: "KI-Basis öffnen", Primary: true}, {ID: "quit", Label: "Installer schließen"}}
	case installFailed:
		v.Title = pick(update, "Aktualisierung nicht abgeschlossen", "Installation nicht abgeschlossen")
		v.Summary = hintFor(w.failure)
		if v.Summary == "" {
			v.Summary = "Eine vorherige Installation bleibt dabei erhalten."
		}
		v.Summary += " Bitte die Internetverbindung prüfen und die Startdatei erneut öffnen. " +
			"Bleibt der Fehler, die technischen Details an den Support senden."
		v.Actions = []webui.Action{{ID: "quit", Label: "Installer schließen"}}
	}
	return v
}

func (w *Install) readyView(v *webui.View, update bool) {
	if update {
		v.Title = "Bereit zum Aktualisieren"
		v.Summary = "KI-Basis ist auf diesem Rechner seit " + w.prepared.Installed.Local().Format("02.01.2006") +
			" eingerichtet. Die Aktualisierung behält Daten, Anmeldung und Einstellungen. Vorher werden die Daten " +
			"gesichert; schlägt etwas fehl, kommt die bisherige Version automatisch zurück."
	} else {
		v.Title = "Bereit zur Installation"
		v.Summary = suitability(w.prepared.Assessment.Level) + " Installiert wird ohne Administratorrechte."
	}
	v.Findings = findings(w.prepared.Assessment)
	v.Choices = []webui.Choice{{
		ID:       choiceRole,
		Label:    "Wie soll dieser Rechner KI-Basis nutzen?",
		Selected: string(w.role),
		Alternatives: []webui.Alternative{
			{Value: string(launcher.RoleAllInOne), Label: "Alles auf diesem Rechner",
				Description: "Zentrale und KI-Server laufen hier. Der einfachste Weg zum Ausprobieren und für einzelne Arbeitsplätze."},
			{Value: string(launcher.RoleAgent), Label: "Mit einer bestehenden Zentrale verbinden",
				Description: "Dieser Rechner wird KI-Server für eine Zentrale an anderer Stelle, oder verwaltet von hier aus andere Linux-Server über SSH."},
		},
	}}
	v.Actions = []webui.Action{
		{ID: "install", Label: pick(update, "Jetzt aktualisieren", "Jetzt installieren"), Primary: true},
		{ID: "quit", Label: "Abbrechen"},
	}
}

func finishedText(role launcher.Role) string {
	if role == launcher.RoleAgent {
		return "KI-Basis läuft und startet ab jetzt automatisch bei der Anmeldung. Als Nächstes in KI-Basis die " +
			"Verbindungsdatei deiner Zentrale wählen, oder andere Linux-Server einrichten."
	}
	return "Zentrale und KI-Server laufen und starten ab jetzt automatisch bei der Anmeldung. " +
		"Als Nächstes in der Zentrale das Modell laden."
}

func suitability(level hardware.Level) string {
	switch level {
	case hardware.Good:
		return "Dieser Rechner ist gut geeignet."
	case hardware.Limited:
		return "Dieser Rechner ist geeignet, mit den unten genannten Einschränkungen."
	default:
		return "Für das Standardmodell reicht dieser Rechner nicht aus. Die Installation ist trotzdem möglich, " +
			"zum Beispiel um ihn mit einer Zentrale zu verbinden oder andere Server zu verwalten."
	}
}

func findings(a hardware.Assessment) []webui.Finding {
	out := make([]webui.Finding, len(a.Findings))
	for i, f := range a.Findings {
		out[i] = webui.Finding{Topic: f.Topic, Level: string(f.Level), Text: f.Text}
	}
	return out
}

func pick(condition bool, yes, no string) string {
	if condition {
		return yes
	}
	return no
}
