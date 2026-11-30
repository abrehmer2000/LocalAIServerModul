# KI-Basis installieren

Du brauchst kein Terminal und musst nichts eintippen.

1. Auf GitHub oben rechts **Code → Download ZIP** wählen.
2. Die ZIP-Datei entpacken.
   - **Windows:** Rechtsklick auf die ZIP-Datei → **Alle extrahieren**.
   - **Mac:** Doppelklick auf die ZIP-Datei.
   - **Linux:** Rechtsklick → **Hier entpacken**.
3. Im entpackten Ordner diesen Ordner `installer` öffnen und die passende Datei
   starten:

| System | Datei | Starten |
|---|---|---|
| Windows 10/11 | `KI-Basis installieren (Windows).cmd` | Doppelklick |
| macOS | `KI-Basis installieren (Mac).command` | Doppelklick |
| Linux (Desktop) | `KI-Basis installieren (Linux).sh` | Doppelklick bzw. Rechtsklick → **Als Programm ausführen** |

Danach öffnet sich ein Fenster mit dem Fortschritt und kurz darauf der Browser.
Das Fortschrittsfenster bitte geöffnet lassen, bis der Browser „abgeschlossen“
meldet.

## Einmalige Sicherheitsabfrage

Diese Vorabversion ist nicht von Apple oder Microsoft signiert. Dein System
fragt deshalb **einmal** nach, ob die Startdatei geöffnet werden darf:

- **Windows:** „Der Computer wurde durch Windows geschützt“ →
  **Weitere Informationen** → **Trotzdem ausführen**.
- **macOS:** Nach der Meldung „… kann nicht geöffnet werden“:
  **Systemeinstellungen → Datenschutz & Sicherheit** → unten bei der Meldung
  **Dennoch öffnen** wählen, dann die Datei erneut doppelklicken.
- **Linux (GNOME):** Falls sich ein Texteditor öffnet: Rechtsklick auf die Datei
  → **Als Programm ausführen**.

Alles Weitere läuft ohne Rückfragen.

## Was passiert dabei?

1. **Vorbereiten:** Der Installer lädt die Programmiersprache Go in einer fest
   vorgegebenen Version von go.dev (etwa 70 MB) und prüft sie anhand einer
   hinterlegten Prüfsumme. Stimmt sie nicht, wird sie gelöscht und die
   Installation bricht ab. Mit Go baut er KI-Basis aus dem heruntergeladenen
   Quellcode.
2. **Rechner prüfen:** Arbeitsspeicher, freier Speicherplatz und Grafikkarte
   werden gemessen. Du siehst, wie gut dein Rechner für das Standardmodell
   geeignet ist. Das ist eine Empfehlung, keine Sperre.
3. **Installieren** (erst nach deinem Klick):
   - Die KI-Laufzeit [llama.cpp](https://github.com/ggml-org/llama.cpp) wird
     in einer fest vorgegebenen, per Prüfsumme gesicherten Version geladen.
     Je nach Grafikkarte sind das 12 bis etwa 780 MB (NVIDIA).
   - Die Laufzeit wird probeweise gestartet. Klappt die Variante für die
     Grafikkarte nicht, wird automatisch die Variante für den Prozessor
     verwendet.
   - Danach wird KI-Basis eingerichtet und mit Verknüpfungen versehen.
   - Zum Schluss werden die nicht mehr benötigten Arbeitsdateien gelöscht.

Dafür ist eine Internetverbindung nötig. Beim ersten Mal dauert es einige
Minuten. Es werden **keine Administratorrechte** benötigt.

## Wo liegt danach was?

| System | Programm | Starten | Deinstallieren |
|---|---|---|---|
| Windows | `%LOCALAPPDATA%\Programs\KI-Basis` | Startmenü oder Desktop | Einstellungen → Apps → KI-Basis |
| macOS | `~/Applications/KI-Basis.app` | Spotlight oder Ordner „Programme“ deines Benutzers | App in den Papierkorb legen |
| Linux | `~/.local/share/KI-Basis` | Anwendungsmenü | Anwendungsmenü → „KI-Basis deinstallieren“ |

Deine Daten (Zugangsschlüssel, Audit-Protokoll, Modelle) liegen getrennt
davon im Benutzerordner für Einstellungen. Die Deinstallation lässt sie
stehen, außer du wählst ausdrücklich etwas anderes. Bei einer erneuten
Installation werden sie wieder verwendet.

## Stand dieser Version

Installation, Verknüpfungen und Deinstallation sind fertig. Noch nicht
enthalten sind:

- der automatische Start im Hintergrund,
- die Einrichtung „Alles auf diesem Rechner“ mit einem Klick (Zentrale, Agent
  und Modell),
- Aktualisieren mit automatischem Rückweg.

Sie folgen in den nächsten Schritten des
[Implementierungsplans](docs/IMPLEMENTIERUNGSPLAN.md).

Für Entwickler: [Architektur des Installers](docs/ARCHITEKTUR.md).
