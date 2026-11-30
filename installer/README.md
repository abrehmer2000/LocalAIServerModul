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

KI-Basis wird direkt aus dem heruntergeladenen Quellcode auf deinem Rechner
gebaut:

1. Der Installer lädt die Programmiersprache Go in einer fest vorgegebenen
   Version von go.dev (etwa 70 MB).
2. Er prüft die Datei anhand einer hinterlegten Prüfsumme. Stimmt sie nicht,
   wird sie gelöscht und die Installation bricht ab.
3. Danach baut er KI-Basis.

Dafür ist eine Internetverbindung nötig. Beim ersten Mal dauert es einige
Minuten.

Es werden **keine Administratorrechte** benötigt. Arbeitsdateien liegen hier:

- **Windows:** `%LOCALAPPDATA%\KI-Basis\installer`
- **macOS:** `~/Library/Caches/KI-Basis/installer`
- **Linux:** `~/.cache/KI-Basis/installer`

## Stand dieser Version

Der Installer baut bereits alle Programme. Das Einrichten auf dem Rechner
(Programmordner, Verknüpfungen, Autostart, KI-Laufzeit und
„Alles auf diesem Rechner“) folgt in den nächsten Schritten des
[Implementierungsplans](docs/IMPLEMENTIERUNGSPLAN.md).

Für Entwickler: [Architektur des Installers](docs/ARCHITEKTUR.md).
