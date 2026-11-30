# KI-Basis installieren

Du brauchst kein Terminal und musst nichts eintippen. Es werden keine
Administratorrechte benötigt.

## 1. Herunterladen und entpacken

1. Auf GitHub oben rechts **Code → Download ZIP** wählen.
2. Die ZIP-Datei entpacken.
   - **Windows:** Rechtsklick auf die ZIP-Datei → **Alle extrahieren**.
   - **Mac:** Doppelklick auf die ZIP-Datei.
   - **Linux:** Rechtsklick → **Hier entpacken**.

## 2. Startdatei öffnen

Im entpackten Ordner diesen Ordner `installer` öffnen und die passende Datei
starten:

| System | Datei | Starten |
|---|---|---|
| Windows 10/11 | `KI-Basis installieren (Windows).cmd` | Doppelklick |
| macOS | `KI-Basis installieren (Mac).command` | Doppelklick |
| Linux (Desktop) | `KI-Basis installieren (Linux).sh` | Doppelklick bzw. Rechtsklick → **Als Programm ausführen** |

Es öffnet sich ein Fenster mit dem Fortschritt und kurz darauf der Browser.
**Das Fortschrittsfenster bitte geöffnet lassen**, bis der Browser „installiert“
meldet. Wer es schließt, bricht die Installation ab.

### Einmalige Sicherheitsabfrage

Diese Vorabversion ist nicht von Apple oder Microsoft signiert. Dein System
fragt deshalb beim ersten Öffnen nach, ob die Startdatei geöffnet werden darf:

- **Windows:** „Der Computer wurde durch Windows geschützt“ →
  **Weitere Informationen** → **Trotzdem ausführen**.
- **macOS:** Nach der Meldung „… kann nicht geöffnet werden“:
  **Systemeinstellungen → Datenschutz & Sicherheit** → unten bei der Meldung
  **Dennoch öffnen** wählen, dann die Datei erneut doppelklicken.
  Liegt der Ordner unter „Downloads“, fragt macOS eventuell noch, ob das
  Terminal auf diesen Ordner zugreifen darf: **Erlauben**.
- **Linux (GNOME):** Falls sich ein Texteditor öffnet: Rechtsklick auf die Datei
  → **Als Programm ausführen**.

Alles Weitere läuft ohne Rückfragen.

## 3. Rolle wählen und installieren

Zuerst baut der Installer KI-Basis und prüft deinen Rechner. Das dauert beim
ersten Mal einige Minuten. Danach siehst du, wie gut der Rechner für das
Standardmodell geeignet ist. Das ist eine Empfehlung, keine Sperre.

<img src="docs/bilder/installer-1-bereit.png" alt="Bereit zur Installation: Prüfergebnis, Rollenwahl und der Knopf „Jetzt installieren“" width="480">

Wähle, wie dieser Rechner KI-Basis nutzen soll:

- **Alles auf diesem Rechner** (empfohlen zum Ausprobieren):
  - Zentrale und KI-Server laufen hier.
  - Der Rechner wird automatisch bei seiner eigenen Zentrale angemeldet.
  - Die Installation gilt erst als erfolgreich, wenn die Zentrale ihn als
    verbunden meldet.
- **Mit einer bestehenden Zentrale verbinden:**
  - Dieser Rechner wird KI-Server für eine Zentrale an anderer Stelle.
  - Oder er richtet von hier aus andere Linux-Server über SSH ein.
  - Nach der Installation öffnet KI-Basis die Seite, auf der du die
    Verbindungsdatei deiner Zentrale wählst. Diese Datei erzeugst du dort
    unter „Server hinzufügen“.

Nach **Jetzt installieren**:

1. Die KI-Laufzeit [llama.cpp](https://github.com/ggml-org/llama.cpp) wird
   geladen, in einer fest vorgegebenen, per Prüfsumme gesicherten Version.
   - **Größe:** je nach Grafikkarte 12 MB bis etwa 820 MB (NVIDIA).
   - **Probestart:** Die Laufzeit wird einmal gestartet. Klappt die Variante
     für die Grafikkarte nicht, wird automatisch die Variante für den
     Prozessor genommen.
2. KI-Basis wird eingerichtet und startet ab jetzt bei jeder Anmeldung im
   Hintergrund.
3. Zum Schluss werden die nicht mehr benötigten Arbeitsdateien gelöscht.

<img src="docs/bilder/installer-2-installation.png" alt="Installation läuft: Fortschritt mit Download-Anzeige der KI-Laufzeit" width="480">

## 4. KI-Basis öffnen

<img src="docs/bilder/installer-3-fertig.png" alt="KI-Basis ist installiert, mit dem Knopf „KI-Basis öffnen“" width="480">

**KI-Basis öffnen** zeigt die Zentrale im Browser, bereits angemeldet. Dort
lädst du mit einem Klick das Modell. Danach beantwortet KI-Basis Anfragen.
Später öffnest du KI-Basis so:

| System | Programm | Öffnen | Deinstallieren |
|---|---|---|---|
| Windows | `%LOCALAPPDATA%\Programs\KI-Basis` | Startmenü oder Desktop | Einstellungen → Apps → KI-Basis |
| macOS | `~/Applications/KI-Basis.app` | Spotlight oder Ordner „Programme“ deines Benutzers | „KI-Basis deinstallieren“ im selben Ordner |
| Linux | `~/.local/share/KI-Basis` | Anwendungsmenü | Anwendungsmenü → „KI-Basis deinstallieren“ |

„Öffnen“ startet KI-Basis, falls es nicht schon im Hintergrund läuft. Stürzt
die Zentrale oder der KI-Server ab, startet KI-Basis sie selbst wieder.

## Aktualisieren

Eine neuere Version installierst du genauso: neue ZIP herunterladen und die
Startdatei öffnen. Der Installer erkennt die bestehende Installation und
schlägt die bisherige Rolle vor.

<img src="docs/bilder/installer-4-aktualisieren.png" alt="Bereit zum Aktualisieren" width="480">

Daten, Anmeldung und Einstellungen bleiben erhalten. Dabei passiert
Folgendes:

1. Vor der Aktualisierung werden deine Daten gesichert. Ausgenommen sind die
   großen Modelldateien, weil sie sich neu laden lassen.
2. Schlägt etwas fehl, kommen die bisherige Version und die gesicherten Daten
   automatisch zurück, und KI-Basis läuft wie vorher.
3. Die letzten drei Sicherungen bleiben in `backups/` im Datenordner liegen.

## Deinstallieren

<img src="docs/bilder/installer-5-deinstallieren.png" alt="KI-Basis deinstallieren, mit der Wahl, die Daten zu behalten" width="480">

Die Deinstallation beendet KI-Basis und entfernt Programme, Verknüpfungen,
Autostart und Arbeitsdateien. Deine Daten (Zugangsschlüssel,
Audit-Protokoll, Modelle) bleiben stehen, außer du wählst ausdrücklich etwas
anderes. Bei einer erneuten Installation werden sie wieder verwendet.

Auf dem Mac bitte nicht nur die App in den Papierkorb legen: KI-Basis läuft im
Hintergrund und startet bei der Anmeldung. „KI-Basis deinstallieren“ beendet
und entfernt alles.

## Wo liegt was?

| | Windows | macOS | Linux |
|---|---|---|---|
| Daten | `%APPDATA%\KI-Basis` | `~/Library/Application Support/KI-Basis` | `~/.config/KI-Basis` |
| Logs für den Support | `…\KI-Basis\logs` | `…/KI-Basis/logs` | `~/.config/KI-Basis/logs` |
| Arbeitsdateien des Installers | `%LOCALAPPDATA%\KI-Basis\installer` | `~/Library/Caches/KI-Basis/installer` | `~/.cache/KI-Basis/installer` |

## Was passiert technisch?

KI-Basis wird direkt aus dem heruntergeladenen Quellcode gebaut:

1. Der Installer lädt die Programmiersprache Go in einer fest vorgegebenen
   Version von go.dev (etwa 70 MB).
2. Er prüft sie anhand einer im Quellcode hinterlegten Prüfsumme. Stimmt sie
   nicht, wird die Datei gelöscht und die Installation bricht ab.
3. Mit Go baut er die Programme.

Dafür ist eine Internetverbindung nötig. Go und alle Zwischendateien werden
nach der Installation gelöscht.

Für Entwickler: [Architektur des Installers](docs/ARCHITEKTUR.md) ·
[Implementierungsplan](docs/IMPLEMENTIERUNGSPLAN.md) ·
[Abnahme auf echten Rechnern](docs/ABNAHME.md).
