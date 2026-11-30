# Implementierungsplan: Installation ohne Terminal

Stand: 30.11.2026 · Status: Plan, noch nicht umgesetzt

## 1. Ziel

Jemand ohne technische Vorkenntnisse soll KI-Basis so installieren können wie
Ollama oder ein Computerspiel:

1. Auf GitHub **Code → Download ZIP** klicken und die ZIP entpacken.
2. Den Ordner `installer` öffnen und **eine** Datei doppelklicken.
3. Im Fenster, das sich öffnet, **„Alles auf diesem Rechner einrichten“** wählen
   und warten.
4. Danach öffnet sich die Zentrale. Sie ist angemeldet, der Server ist verbunden
   und das Modell wird geladen. Ab jetzt startet KI-Basis ein Programmsymbol
   bzw. der Autostart.

Der Nutzer tippt dabei **keinen einzigen Befehl**. Signatur, Notarisierung,
automatische Updates und eine Download-Webseite (Stufe C) sind bewusst **nicht**
Teil dieses Plans.

## 2. Leitentscheidungen

| Entscheidung | Begründung |
|---|---|
| **Der Installer liegt in `installer/` mit eigenem `go.mod`.** Er importiert nichts aus `internal/` oder `cmd/`. | Er ist komplett getrennt vom Kern. Der Kern bleibt ohne Installer nutzbar und testbar. |
| **Der Installer spricht mit dem Kern nur über bestehende Schnittstellen**: CLI-Befehle (`quickstart`, `agent-ui`, `agent-bootstrap`) und die Admin-HTTP-API (`POST /admin/enroll`). | Für diesen Plan sind **keine Änderungen am Kern** nötig (siehe Abschnitt 6). |
| **Die Programme werden aus dem heruntergeladenen Quellcode auf dem Rechner des Nutzers gebaut.** Dafür lädt der Installer eine fest gepinnte Go-Version, prüft sie per SHA-256 und löscht sie danach wieder. | Installiert wird genau der Code, der heruntergeladen wurde, auch von einem Entwicklungszweig. Es gibt keinen Release-Prozess, keine Binärdateien in Git und keine Versionsabweichung. |
| **Lokal gebaute oder per Skript geladene Dateien tragen kein Quarantäne- bzw. „Mark of the Web“-Kennzeichen.** | Ohne Signatur blockieren macOS Gatekeeper und Windows SmartScreen deshalb nur die **eine Startdatei**, nicht das installierte Programm. |
| **Die KI-Laufzeit `llama-server` kommt aus den offiziellen llama.cpp-Releases**, mit festgelegter Build-Nummer und SHA-256. Mitgeliefert werden CPU und Metal; CUDA bzw. Vulkan nur, wenn eine NVIDIA-GPU erkannt wird. | Das ist der vereinbarte Laufzeitvorschlag. Die Datei landet in `runtime/` neben `ki-basis`, wo der Kern sie bereits sucht (`agentui.go`). |
| **Die Oberfläche läuft im Browser**: eine lokale Seite auf 127.0.0.1, wie Zentrale und Manager. | Kein cgo und kein Xcode nötig. Der Bau bleibt auf allen Systemen identisch, das Aussehen ist einheitlich. |
| **Installiert wird pro Benutzer, ohne Admin- oder Root-Rechte.** | Es gibt keine Passwortabfrage und keine systemweiten Änderungen. |

### Ehrliche Grenze ohne Signatur

Jedes Betriebssystem fragt **einmal** nach, ob die Startdatei aus dem Internet
geöffnet werden darf:

- **macOS:** Systemeinstellungen → Datenschutz & Sicherheit → „Dennoch öffnen“.
- **Windows:** „Weitere Informationen“ → „Trotzdem ausführen“.
- **Linux (GNOME):** Rechtsklick → „Start erlauben“.

Ohne Zertifikat lässt sich diese Nachfrage nicht vermeiden. Sie wird in der
`LIESMICH` mit Bildern erklärt. Alles danach läuft ohne weitere Warnung.

Unter macOS und Windows bleibt außerdem für einige Sekunden ein Fenster mit
Fortschrittstext sichtbar: das Terminal bzw. ein PowerShell-Fenster. Der
Nutzer tippt dort nichts ein, und das Fenster schließt sich selbst. Der Grund
für macOS steht in Abschnitt 4.1.

## 3. Ordnerstruktur

```
installer/
  LIESMICH.md                      # Bildanleitung: entpacken, doppelklicken, Sicherheitsabfrage
  KI-Basis installieren (Mac).command
  KI-Basis installieren (Windows).cmd
  KI-Basis installieren (Linux).desktop
  bootstrap/
    bootstrap-unix.sh              # Mac + Linux: Go holen/prüfen, bauen, Installer starten
    bootstrap-windows.ps1          # Windows: dasselbe
    toolchain.json                 # gepinnte Go-Version + SHA-256 je OS/Arch
  go.mod                           # eigenes Modul "kibasis-installer", unabhängig vom Kern
  cmd/
    installer/                     # Installationsassistent (Browser-UI), läuft einmal
    launcher/                      # installiertes Programm „KI-Basis“: startet, überwacht, öffnet
  internal/
    platform/                      # Pfade, Verknüpfungen, Autostart, Deinstallation je OS
    runtime/                       # Laufzeit-Manifest lesen, laden, prüfen, entpacken
    hardware/                      # RAM, Plattenplatz, Apple Silicon, NVIDIA-Erkennung
    core/                          # Aufruf der ki-basis-CLI und der Admin-API (einzige Kopplung)
    ui/                            # eingebettete HTML/CSS/JS-Seiten des Assistenten
  runtime-manifest.json            # llama.cpp-Build, Assets und SHA-256 je Plattform/Beschleuniger
  tools/
    update-manifests.go            # Entwicklerwerkzeug: Manifeste auf neue Go-/llama.cpp-Version heben
```

Die drei Startdateien liegen ganz oben, damit man sie sofort sieht. Die gesamte
Logik steckt im Go-Programm. Die Skripte bleiben kurz und dumm.

## 4. Ablauf im Detail

### 4.1 Startdatei (je Betriebssystem)

Alle drei Startdateien tun dasselbe:

1. **Prüfen, ob die ZIP richtig entpackt wurde.** Unter Windows laufen Dateien
   sonst direkt aus der ZIP-Ansicht in einem Temp-Ordner. Wenn das passiert,
   erscheint ein verständlicher Dialog: „Bitte zuerst *Alle extrahieren* wählen.“
2. **Das passende Bootstrap-Skript starten.**

- **Mac:** `.command` (Terminal mit Fortschrittstext).
  - Eine `.app` würde wegen *App Translocation* aus einem zufälligen,
    schreibgeschützten Pfad starten. Dort fände sie den Quellcode-Ordner nicht.
    Deshalb kein `.app` als Startdatei.
  - Das Skript entfernt das Quarantäne-Attribut nur im eigenen
    entpackten Ordner (`xattr -dr com.apple.quarantine`).
  - Am Ende schließt es sein Terminalfenster selbst.
- **Windows:** `.cmd` mit einer einzigen Zeile, die
  `powershell -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File …`
  startet. Das Konsolenfenster ist nur kurz zu sehen. PowerShell zeigt den
  Fortschritt in einem kleinen WinForms-Fenster.
- **Linux:** `.desktop` mit `Terminal=false`. Fortschritt über `zenity`, falls
  vorhanden, sonst direkt im Browser.

### 4.2 Bootstrap (ca. 1–3 Minuten, einmalig)

1. Betriebssystem und Architektur ermitteln. Unterstützt werden darwin-arm64,
   darwin-amd64 (Pilot), windows-amd64, linux-amd64 und linux-arm64.
2. Eine vorhandene Go-Installation mit passender Version direkt verwenden.
   Sonst das offizielle Go-Archiv laut `toolchain.json` von go.dev laden,
   **SHA-256 prüfen** und in einen Cache-Ordner entpacken.
3. Bauen mit `CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath`:
   - Kern: `../cmd/ki-basis` → `ki-basis[.exe]`
   - Installer: `./cmd/installer`
   - Launcher: `./cmd/launcher` (Windows: `-H=windowsgui`, also ohne
     Konsolenfenster)
   - Linux-Agenten amd64/arm64 für den SSH-Assistenten (wie heute im
     CI-Paket)
4. Den Installer starten. Er öffnet den Browser, das Bootstrap-Fenster schließt
   sich.
5. Bei Fehlern (kein Internet, zu wenig Platz, Prüfsumme falsch) erscheint ein
   Klartext-Dialog mit „Erneut versuchen“. Ein Protokoll landet in
   `installer/installer-log.txt`, ohne Geheimnisse.

Hinweis: Mit Go 1.23 oder neuer signiert der Go-Linker darwin/arm64-Binärdateien
automatisch ad hoc. Damit laufen sie auf Apple Silicon ohne weitere Schritte.

### 4.3 Installationsassistent (Browser, 127.0.0.1, zufälliger Port + Einmal-Token)

| Schritt | Inhalt |
|---|---|
| **1 Willkommen** | Ein Satz zur Funktion, Hinweis auf benötigten Platz und Internet. |
| **2 Rolle** | Groß vorausgewählt: **Alles auf diesem Rechner** (Zentrale + Agent + Modell). Darunter klein: **Diesen Rechner mit einer bestehenden Zentrale verbinden** und **Nur Verwaltung / Linux-Server über SSH einrichten**. |
| **3 Prüfung** | RAM, freier Speicherplatz, Apple Silicon/Metal, NVIDIA (`nvidia-smi`), belegte Ports. Klare Ampel: „Passt“ / „Langsam, aber möglich (CPU)“ / „Zu wenig Speicher für Gemma 4 – Abbruch empfohlen“. |
| **4 Installieren** | Fortschrittsbalken: Programm kopieren → KI-Laufzeit laden und prüfen → Verknüpfungen → Autostart → Dienste starten. |
| **5 Fertig** | Knopf **„KI-Basis öffnen“** öffnet die Zentrale angemeldet und startet den Modelldownload. |

Es gibt „Erweiterte Einstellungen“ (Installationsordner, Ports, Autostart aus),
standardmäßig zugeklappt.

### 4.4 Was installiert wird

| | Programm | Daten (unverändert, wie heute im Kern) | Verknüpfung | Autostart |
|---|---|---|---|---|
| **macOS** | `~/Applications/KI-Basis.app`. Ein Bundle aus Textdateien plus den gebauten Binärdateien, nicht in Quarantäne. | `~/Library/Application Support/KI-Basis/…` | Launchpad/Spotlight über `~/Applications` | LaunchAgent `~/Library/LaunchAgents/de.ki-basis.launcher.plist` (`RunAtLoad`, `KeepAlive`) |
| **Windows** | `%LOCALAPPDATA%\Programs\KI-Basis\` | `%APPDATA%\KI-Basis\…` | Startmenü + Desktop (`.lnk`) | `HKCU\…\Run` → `KI-Basis.exe --background` |
| **Linux** | `~/.local/share/KI-Basis/` | `~/.config/KI-Basis/…` | `~/.local/share/applications/ki-basis.desktop` | systemd-Benutzerdienst `ki-basis.service` |

Die Programmdateien:

- `ki-basis` (Kern)
- `KI-Basis` (Launcher)
- `runtime/llama-server` + Bibliotheken
- `agents/linux-*/ki-basis`
- `install.json` (Rolle, Version, Pfade, Ports)

**Deinstallation:** Der Launcher hat ein Unterprogramm `--uninstall`, das
Programm, Verknüpfungen und Autostart entfernt. Unter Windows ist es zusätzlich
als Eintrag in „Apps & Features“ registriert (`HKCU\…\Uninstall`). Die
Benutzerdaten (Schlüssel, Audit, Modelle) bleiben erhalten. Löschen geht nur
mit einem ausdrücklichen zweiten Häkchen.

**Neue Version:** Eine neuere ZIP herunterladen und erneut die Startdatei
öffnen. Der Installer erkennt die bestehende Installation und bietet
„Aktualisieren“ an:

1. Dienste stoppen.
2. Die alte Programmversion nach `previous/` verschieben.
3. Die neue Version einsetzen und starten.
4. Startet sie nicht, wird automatisch die alte Version zurückgeholt.

Die Daten bleiben unangetastet.

### 4.5 Launcher „KI-Basis“ (das installierte Programm)

- **`--background`** (Autostart): überwacht je nach Rolle die Prozesse
  - `ki-basis quickstart --dir <Daten>/Zentrale` (ohne Browser)
  - `ki-basis agent-ui --dir <Daten>/agent --open-browser=false --quiet-setup`

  Abgestürzte Prozesse startet er mit Backoff neu. Es läuft immer nur eine
  Instanz (Sperrdatei + lokaler Steuerport).
- **Doppelklick auf das Programmsymbol:** Läuft der Hintergrund nicht, wird er
  gestartet. Dann öffnet sich die Zentrale **bereits angemeldet** über dieselbe
  `#access=`-URL, die `quickstart` heute schon verwendet. Der Schlüssel wird
  aus `access.json` im Datenordner gelesen. Das Abtippen des Schlüssels aus dem
  Terminal entfällt damit.
- **Rolle „Mit bestehender Zentrale verbinden“:** öffnet die vorhandene
  Agent-Einrichtung (`agent-ui`). Dort wählt man die Verbindungsdatei wie heute
  per Dateidialog.
- **Rolle „Nur Verwaltung“:** öffnet den Manager mit dem SSH-Assistenten.

### 4.6 „Alles auf diesem Rechner“ ohne Zwischenschritte

Das ist bisher der umständlichste Weg (zwei Programme plus Verbindungsdatei).
Der Installer automatisiert ihn mit vorhandenen Schnittstellen:

1. Den Launcher im Hintergrund starten; er startet die Zentrale. Warten, bis
   `https://127.0.0.1:8443` mit der eigenen CA (`pki/ca.crt`) antwortet.
2. Mit dem Admin-Schlüssel aus `access.json`
   `POST /admin/enroll {"id":"dieser-rechner","gateway":"https://127.0.0.1:8443"}`
   aufrufen. Die Antwort ist die einmalige Verbindungsdatei; sie wird privat
   (0600) im Installer-Arbeitsordner gespeichert.
3. `ki-basis agent-bootstrap --dir <Daten>/agent --bundle <Datei>` ausführen.
   Das prüft die Verbindung, meldet den Agenten an und verbraucht den Code
   genau einmal.
4. Die Verbindungsdatei löschen und die Rolle „Zentrale + Agent“ in
   `install.json` eintragen. Ab jetzt startet `--background` beide Prozesse.
5. Die Zentrale angemeldet öffnen. Der neue Server ist sichtbar, der
   Gemma-Download kann mit einem Klick starten.

### 4.7 KI-Laufzeit

`runtime-manifest.json` enthält eine festgelegte llama.cpp-Build-Nummer. Je
Plattform ist darin hinterlegt: Asset-Name, URL auf `github.com/ggml-org/llama.cpp/releases`,
SHA-256, Lizenzhinweis und Beschleuniger.

| Plattform | Standard (immer) | Zusätzlich bei Erkennung |
|---|---|---|
| macOS arm64 | `macos-arm64` (Metal) | – |
| macOS x64 | `macos-x64` (CPU) | – |
| Windows x64 | `win-cpu-x64` | NVIDIA: `win-cuda-…-x64` + `cudart-…` |
| Linux x64 | `ubuntu-x64` (CPU) | NVIDIA/AMD/Intel-GPU: `ubuntu-vulkan-x64` |
| Linux arm64 | CPU-Build, falls im Release vorhanden; sonst klarer Hinweis + bestehender Laufzeit-Import | – |

Ablauf:

1. Herunterladen, SHA-256 prüfen und Pfade beim Entpacken absichern (wie in
   `runtime_install.go` des Kerns). Symlinks der Bibliotheken sind nur
   innerhalb des Zielordners erlaubt.
2. Mit `llama-server --version` testen, bevor die Laufzeit als „bereit“ gilt.
3. Schlägt die GPU-Variante fehl, wird automatisch auf CPU zurückgefallen und
   das im Assistenten angezeigt.

Die Laufzeit liegt in `<Programm>/runtime/`, wo der Kern bereits sucht. Für den
Kern ändert sich nichts.

`tools/update-manifests.go` ist ein Werkzeug für Entwickler. Es liest ein neues
llama.cpp-Release bzw. eine neue Go-Version, lädt die Assets, berechnet die
SHA-256 und schreibt beide Manifeste neu. Diese Änderung wird bewusst per
Commit/PR geprüft.

## 5. Arbeitspakete

Jedes Paket ist für sich lieferbar und testbar.

| # | Paket | Ergebnis / Abnahme |
|---|---|---|
| **1** | Gerüst | `installer/` mit eigenem `go.mod`, leere Programme `installer` und `launcher`, CI-Job baut sie auf allen drei Systemen. Kein Import aus `localaiserver/…`, per CI-Prüfung erzwungen. |
| **2** | Bootstrap + Startdateien | Doppelklick → Go wird geladen und geprüft → alle Binärdateien gebaut → leere Installer-Seite öffnet sich. Getestet mit echter **GitHub-„Download ZIP“** auf macOS, Windows und Ubuntu Desktop: Ausführrechte, Leerzeichen und Umlaute im Pfad, Start direkt aus der ZIP-Ansicht. |
| **3** | Hardware-Prüfung + Laufzeit | `runtime-manifest.json` + `update-manifests`; Download, Prüfung, Entpacken und `--version`-Test; GPU-Erkennung mit CPU-Rückfall. |
| **4** | Installation & Plattformintegration | Kopieren nach Programmordner, Verknüpfungen, Autostart, `install.json`, Deinstallation (inkl. „Apps & Features“). |
| **5** | Launcher | `--background` als Wächter, ein Instanz-Schutz, automatisch angemeldete Zentrale per Doppelklick. |
| **6** | „Alles auf diesem Rechner“ | Automatische Anmeldung des lokalen Agenten (4.6). Abnahme: frischer Rechner → Startdatei → nach Abschluss Zentrale mit verbundenem Server; Modelldownload und Testantwort funktionieren. |
| **7** | Weitere Rollen + Aktualisieren | Rollen „Mit Zentrale verbinden“ und „Nur Verwaltung“; Update mit `previous/` und automatischem Rückweg. |
| **8** | Anleitung & Aufräumen | `installer/LIESMICH.md` mit Bildern je System; README-Einstieg verweist zuerst auf den Installer. Die alten Startskripte unter `packaging/` bleiben für Administratoren und CI-Pakete erhalten. |

Reihenfolge: 1 → 2 → 3 → 4 → 5 → 6 ergibt die erste vollständig nutzbare
Version. 7 und 8 folgen direkt danach.

## 6. Kopplung an den Kern

Der Installer verlässt sich nur auf diese bestehenden Verträge:

- **CLI:**
  - `ki-basis quickstart --dir --port --gateway-port [--open-browser]`
  - `ki-basis agent-ui --dir --port --open-browser=false --quiet-setup`
  - `ki-basis agent-bootstrap --dir --bundle`
  - `ki-basis --help`
- **Dateien im Zentralen-Datenordner:** `config.json`, `access.json` bzw.
  `admin-access.json` (Schlüssel `key`), `pki/ca.crt`.
- **Admin-API:** `POST /admin/enroll` (Bearer-Admin-Schlüssel, `X-User-ID`).
- **Laufzeitsuche:** `<Ordner von ki-basis>/runtime/llama-server[.exe]`.
- **Browser-Anmeldung:** Fragment `#access=<base64url({"key","user"})>`.

Ein CI-Vertragstest baut den Kern und prüft genau diese Punkte. Ändert sich
eine davon im Kern, schlägt er an, statt dass der Installer still bricht.

Optionale, kleine Verbesserungen am Kern. Sie sind **nicht** nötig, machen den
Installer aber robuster:

- **`ki-basis version`** gibt Version und Commit aus, für die Anzeige im
  Assistenten und für Updates.
- **Ein Health-Endpunkt ohne Schlüssel** (nur „läuft“) für den Wächter.
- **Autostart für macOS im Agenten** (`autostart_other.go` meldet heute „nicht
  unterstützt“). Mit dem Launcher ist das nicht mehr nötig, weil der
  LaunchAgent den Launcher startet.

## 7. Tests

- **Automatisch (CI, alle drei Systeme):**
  - Bootstrap + Installer im Modus `--unattended --role all-in-one` gegen ein
    winziges Testmodell (`scripts/prepare_test_model.py`)
  - Installieren → Autostart-Eintrag vorhanden → Zentrale antwortet → Agent
    verbunden → Streaming-Antwort → Deinstallieren → nichts bleibt im
    Programmordner
  - Zusätzlich: Vertragstest (Abschnitt 6), Pfade mit Leerzeichen und Umlauten,
    Prüfsummenfehler muss abbrechen
- **Manuell je Version:**
  - Echte „Download ZIP“ auf frischem Mac (Apple Silicon), Windows 11 und
    Ubuntu Desktop LTS
  - Eine zweite Person ohne Hilfestellung, entsprechend dem Abnahmekriterium
    im Produktionsplan
  - Neustart des Rechners: Läuft alles wieder ohne Zutun?
  - Update von der Vorversion und Rückweg

## 8. Risiken und offene Punkte

- **Virenscanner:** Frisch gebaute, unsignierte Go-Programme werden unter
  Windows gelegentlich von Defender verdächtigt. Gegenmaßnahme: sprechende
  Programmnamen, keine Selbstentpackung, Hinweis in der LIESMICH. Endgültig hilft
  nur Signatur (Stufe C).
- **Internet während der Installation** ist nötig (Go-Module, Go-Toolchain,
  Laufzeit, später das Modell). Ein Offline-Paket wäre ein späterer Ausbau.
- **Platz:** Die Go-Toolchain und der Build-Cache brauchen vorübergehend ca.
  500 MB und werden danach gelöscht. Das Gemma-Modell braucht zusätzlich
  mehrere GB; die Prüfung in Schritt 3 warnt vorher.
- **Linux-Desktops** unterscheiden sich darin, wie `.desktop`-Dateien gestartet
  werden. Unterstützt wird zunächst Ubuntu Desktop LTS (GNOME). Für
  Linux-Server ohne Oberfläche bleibt der SSH-Assistent aus dem Manager der
  empfohlene Weg.
- **macOS Intel** ist Pilotstatus, weil im Kern bisher nur Apple Silicon geprüft
  ist.
- **Ports 3000/8443** könnten belegt sein. Der Installer wählt dann freie Ports
  und speichert sie in `install.json`.

## 9. Bewusst nicht enthalten (später)

Code-Signatur und Notarisierung, automatische Update-Prüfung, Download-Webseite,
`.dmg`/`.msi`/`.deb`-Pakete, Symbol in Menüleiste bzw. Infobereich (bräuchte cgo
bzw. Xcode auf dem Zielrechner), Offline-Installationspaket.
