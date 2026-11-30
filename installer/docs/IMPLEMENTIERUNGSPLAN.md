# Implementierungsplan: Installation ohne Terminal

Stand: 30.11.2026 · Status: Pakete 1–8 umgesetzt; offen ist die manuelle Abnahme ([ABNAHME.md](ABNAHME.md)).
Der Ist-Stand und seine Begründungen stehen in [ARCHITEKTUR.md](ARCHITEKTUR.md); die Abschnitte 1–9 zeigen die ursprüngliche Planung, Abweichungen fasst Abschnitt 10 zusammen.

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
| **Die KI-Laufzeit `llama-server` kommt aus den offiziellen llama.cpp-Releases**, mit festgelegter Build-Nummer und SHA-256. Mitgeliefert werden CPU und Metal; CUDA bzw. Vulkan nur, wenn eine NVIDIA-GPU erkannt wird. *(Umgesetzt: nichts wird mitgeliefert, die passende Variante wird bei der Installation geladen; siehe Abschnitt 10.)* | Das ist der vereinbarte Laufzeitvorschlag. Die Datei landet in `runtime/` neben `ki-basis`, wo der Kern sie bereits sucht (`agentui.go`). |
| **Die Oberfläche läuft im Browser**: eine lokale Seite auf 127.0.0.1, wie Zentrale und Manager. | Kein cgo und kein Xcode nötig. Der Bau bleibt auf allen Systemen identisch, das Aussehen ist einheitlich. |
| **Installiert wird pro Benutzer, ohne Admin- oder Root-Rechte.** | Es gibt keine Passwortabfrage und keine systemweiten Änderungen. |

### Ehrliche Grenze ohne Signatur

Jedes Betriebssystem fragt **einmal** nach, ob die Startdatei aus dem Internet
geöffnet werden darf:

- **macOS:** Systemeinstellungen → Datenschutz & Sicherheit → „Dennoch öffnen“.
- **Windows:** „Weitere Informationen“ → „Trotzdem ausführen“.
- **Linux (GNOME):** Rechtsklick → „Als Programm ausführen“.

Ohne Zertifikat lässt sich diese Nachfrage nicht vermeiden. Sie wird in
`installer/README.md` erklärt. Alles danach läuft ohne weitere Warnung.

Auf allen Systemen ist während der Installation ein Fenster mit
Fortschrittstext sichtbar (Terminal bzw. Konsole). Der Nutzer tippt dort
nichts ein. Das Fenster ist zugleich die Lebensader des Installers: Wer es
schließt, bricht die Installation ab.

## 3. Ordnerstruktur

Endstand nach Paket 8; die Zuständigkeiten der Pakete und ihre Begründungen
stehen in [ARCHITEKTUR.md](ARCHITEKTUR.md).

```
installer/
  README.md                        # Anleitung für Nutzer (GitHub zeigt sie im Ordner an)
  KI-Basis installieren (Mac).command
  KI-Basis installieren (Windows).cmd
  KI-Basis installieren (Linux).sh
  bootstrap/
    bootstrap-unix.sh              # Mac + Linux: Go holen/prüfen, Installer bauen und starten
    bootstrap-windows.ps1          # Windows: dasselbe
    toolchain.txt                  # gepinnte Go-Version + SHA-256 je OS/Arch (zeilenbasiert)
  go.mod                           # eigenes Modul localaiserver/installer, unabhängig vom Kern
  cmd/
    installer/                     # Installationsassistent und Deinstallation (Browser-UI)
    launcher/                      # installiertes Programm: Öffnen, Wächter, Status
  internal/
    platform/                      # unterstützte OS/Architektur-Paare
    toolchainlock/                 # Format von toolchain.txt
    source/                        # Prüfung des heruntergeladenen Quellbaums
    gobuild/                       # hermetischer Aufruf der Go-Toolchain
    bundle/                        # welche Programme gebaut werden, Staging
    progress/                      # Fortschrittszustand
    webui/                         # lokale Browseroberfläche (eingebettete Seiten)
    browser/                       # Standardbrowser öffnen
    hardware/                      # Rechnerprüfung und Bewertung
    download/, archive/            # geprüfter Download, sicheres Entpacken
    engine/                        # llama.cpp-Manifest, Auswahl, Probestart
    install/                       # Ordner, atomares Platzieren, Verknüpfungen, Autostart, Sicherung
    core/                          # einzige Kopplung an Kern-CLI und Admin-API
    launcher/, proc/, poll/        # Wächter, Steuerschnittstelle, Prozessgruppen
    notice/                        # native Fehlermeldungen des Launchers
    setup/                         # Installations- und Deinstallationsschritte
    wizard/                        # Dialogzustände der Browseroberfläche
  tools/
    pintoolchain/                  # Entwicklerwerkzeug: toolchain.txt aus go.dev erzeugen
    pinengine/                     # Entwicklerwerkzeug: engine/manifest.json aus GitHub erzeugen
  docs/                            # Plan, Architektur, Abnahme, Bilder der Anleitung
```

## 4. Ablauf im Detail

### 4.1 Startdatei (je Betriebssystem)

Die Startdateien sind dünne Einstiegspunkte. Sie rufen nur das passende
Bootstrap-Skript auf.

- **Mac:** `.command` öffnet sich im Terminal.
  - Eine `.app` würde wegen *App Translocation* aus einem zufälligen,
    schreibgeschützten Pfad starten. Dort fände sie den Quellcode-Ordner nicht.
  - Quarantäne-Attribute werden **nicht** entfernt. Das ist unnötig, weil alle
    Programme lokal gebaut werden.
- **Windows:** `.cmd` startet PowerShell im selben Konsolenfenster.
  - Vorher prüft sie, ob die ZIP entpackt wurde. Sonst liefe sie aus der
    ZIP-Ansicht in einem Temp-Ordner. In diesem Fall gibt es einen
    verständlichen Hinweis auf „Alle extrahieren“.
  - Bei einem Fehler bleibt das Fenster offen.
- **Linux:** ausführbares `.sh`.
  - Aktuelle Dateimanager starten `.desktop`-Dateien außerhalb fester Ordner
    nicht. Ein ausführbares Skript funktioniert überall.
  - Ohne Terminal öffnet sich das Skript selbst in einem Terminalfenster
    (`x-terminal-emulator`, `gnome-terminal`, `konsole`, `xfce4-terminal`,
    `xterm`).

### 4.2 Bootstrap (ca. 1 Minute, einmalig; danach Sekunden)

1. Betriebssystem und Architektur ermitteln. Unterstützt werden darwin-arm64,
   darwin-amd64 (Pilot), windows-amd64, windows-arm64, linux-amd64 und
   linux-arm64. Unter Rosetta wird Apple Silicon richtig erkannt.
2. Immer die in `toolchain.txt` gepinnte Go-Version verwenden, auch wenn Go
   schon installiert ist. Grund: Reproduzierbarkeit.
   - Das Archiv kommt von go.dev und wird per **SHA-256** geprüft. Bei
     Abweichung wird es gelöscht und die Installation bricht ab.
   - Es wird atomar in den Cache entpackt und bei späteren Läufen
     wiederverwendet.
3. Nur den **Installer** bauen, in derselben hermetischen Umgebung, die der
   Installer später selbst verwendet. Ein Test prüft den Gleichlauf.
4. Den Installer im Vordergrund starten. Er öffnet den Browser und baut dort
   mit sichtbarem Fortschritt:
   - Kern `ki-basis[.exe]`
   - Linux-Agenten amd64/arm64 für den SSH-Assistenten

   Ziel ist `<Cache>/staging/`. Der Launcher kommt mit Paket 5 hinzu.
5. Bei Fehlern steht eine Klartextmeldung in Konsole und Browser, im Browser
   zusätzlich die Compiler-Ausgabe unter „Technische Details“.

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
| **Windows** | `%LOCALAPPDATA%\Programs\KI-Basis\` | `%APPDATA%\KI-Basis\…` | Startmenü + Desktop (`.lnk`) | `HKCU\…\Run` → Launcher `--background` (Name ohne reine Groß-/Kleinschreibungs-Abweichung zu `ki-basis.exe`) |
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
| **1** ✅ | Gerüst | `installer/` mit eigenem `go.mod`, Programm `installer`, CI auf allen drei Systemen. Kein Import aus dem Kern, per CI-Prüfung erzwungen. Den Launcher gibt es erst mit Paket 5 (kein leeres Programm auf Vorrat). |
| **2** ✅ | Bootstrap + Startdateien | Doppelklick → Go wird geladen und geprüft → Programme werden mit Fortschritt im Browser gebaut. CI prüft das mit `git archive` (= „Download ZIP“) auf allen drei Systemen. **Offen:** manuelle Abnahme per Doppelklick auf echten Desktops (Gatekeeper/SmartScreen-Abfrage, Linux-Dateimanager). |
| **3** ✅ | Hardware-Prüfung + Laufzeit | Eingebettetes `internal/engine/manifest.json`, erzeugt von `tools/pinengine` aus GitHubs Release-Prüfsummen und von der CI laufend gegengeprüft. Download, Prüfung, sicheres Entpacken, `--version`-Test; Auswahl Metal → CUDA → Vulkan → CPU mit automatischem Rückfall. Die Hardware-Prüfung berät, sie sperrt nicht. |
| **4** ✅ | Installation & Plattformintegration | Atomares Platzieren mit Erhalt der vorherigen Installation bei Fehlern, Verknüpfungen (Startmenü/Desktop, Anwendungsmenü, App-Bundle), Eintrag unter „Installierte Apps“, `install.json`, Aufräumen der Arbeitsdateien, Deinstallation mit Wahl „Daten behalten“. CI prüft den ganzen Lebenszyklus auf allen drei Systemen. **Offen:** manuelle Abnahme auf echten Desktops. **Verschoben:** Autostart nach Paket 5, weil sein Ziel der Launcher ist. |
| **5** ✅ | Launcher + Autostart | Wächter mit Neustart nach Absturz, Einzelinstanz-Sperre, lokale Steuerschnittstelle, Windows-Job-Objekt; Doppelklick öffnet die Zentrale angemeldet; Autostart (LaunchAgent, XDG, `HKCU\…\Run`); Verknüpfungen zeigen auf den Launcher; native Fehlermeldungen. |
| **6** ✅ | „Alles auf diesem Rechner“ | Zentrale vorübergehend starten → `POST /admin/enroll` → `agent-bootstrap` → Übergabe an den Wächter → Erfolg erst, wenn die Zentrale den Agenten als verbunden meldet. Wiederholbar (Ports, Zentrale, Anmeldung bleiben erhalten). Kleine Kernkorrektur: `agent-bootstrap` findet `llama-server.exe` unter Windows. **Offen:** Abnahme mit Modell und GPU auf echter Hardware. |
| **7** ✅ | Rollen + Aktualisieren | Zwei Rollen (siehe Abschnitt 10): „Alles auf diesem Rechner“ und „Mit einer bestehenden Zentrale verbinden“, mit Konfliktprüfung bei Rollenwechseln. Aktualisieren über dieselbe Startdatei: Datensicherung ohne Modelle, bisherige Version als `.previous`, automatischer Rückweg für Programme und Daten. CI prüft Aktualisierung und beide Rollen; der Rückweg ist per Unit-Test und lokal mit erzwungenem Fehler geprüft. |
| **8** ✅ | Anleitung & Aufräumen | `installer/README.md` als Anleitung mit Bildern des echten Installers, Einstieg im Haupt-README, Abnahme-Checkliste `docs/ABNAHME.md`, Architektur und Plan auf dem Endstand. Die Startskripte unter `packaging/` bleiben für Administratoren und die CI-Pakete erhalten. |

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
- **Linux-Desktops** unterscheiden sich darin, ob ein Doppelklick ein
  ausführbares Skript startet. Unterstützt wird zunächst Ubuntu Desktop LTS (GNOME). Für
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

## 10. Abweichungen vom ursprünglichen Plan

Jede Abweichung ist bewusst entschieden; die Begründungen im Einzelnen stehen
in [ARCHITEKTUR.md](ARCHITEKTUR.md) unter „Bewusste Entscheidungen“.

| Plan | Umsetzung | Warum |
|---|---|---|
| Installationsdatei je System, Signatur später | Startdatei im Quellcode-ZIP; Programme werden lokal aus dem Quellcode gebaut | Ohne Signatur blockieren Gatekeeper/SmartScreen lokal gebaute Programme nicht; installiert wird genau der heruntergeladene Stand |
| `.desktop`-Startdatei unter Linux | ausführbares `.sh`, das sich selbst im Terminal öffnet | Aktuelle Dateimanager starten `.desktop` außerhalb fester Ordner nicht |
| Fortschrittsdialog unter Windows (WinForms) | sichtbare Konsole wie auf Mac/Linux | robuster, kein Threading in PowerShell |
| vorhandenes Go nutzen | immer die gepinnte Go-Version | reproduzierbar |
| `toolchain.json`, `runtime-manifest.json` | zeilenbasiertes `toolchain.txt`; eingebettetes `internal/engine/manifest.json` | Skripte lesen es ohne Zusatzwerkzeuge; Installer nutzt genau das Manifest seines Quellbaums |
| Autostart in Paket 4 | Paket 5 | sein Ziel ist der Launcher |
| Symbol in Menüleiste/Infobereich | nicht umgesetzt (Abschnitt 9) | bräuchte cgo bzw. Xcode auf dem Zielrechner |
| Drei Rollen | zwei Rollen | „Verbinden“ und „Verwalten“ sind im Kern dieselbe Oberfläche |
| `LIESMICH.md` | `installer/README.md` | GitHub zeigt die README beim Öffnen des Ordners an |
| keine Kernänderung | eine Korrektur: `agent-bootstrap` findet `llama-server.exe` unter Windows | Fehler des Kerns, kein Installer-Code |
| Laufzeit: CPU und Metal mitliefern, CUDA bzw. Vulkan bei Bedarf laden | **Keine** Variante wird mitgeliefert. Bei der Installation wird die für die Hardware beste Variante geladen (Metal → CUDA → Vulkan → CPU; Vulkan auch für AMD/Intel-GPUs unter Linux), per SHA-256 geprüft und probegestartet; scheitert sie, folgt die CPU-Variante | Das Repository bleibt frei von Binärdateien (der Download ist ohnehin Quellcode, gebaut wird lokal), und die gepinnten Prüfsummen geben dieselbe Sicherheit wie mitgelieferte Dateien. Folge: Die Installation braucht Internet (wie schon für Go und die Go-Module) |
| Ampel mit „Abbruch empfohlen“ | Hinweise mit Einstufung; die Prüfung berät, sperrt aber nie | Auch ein schwacher Rechner kann sinnvoll als Verwaltungsrechner oder für die zweite Rolle dienen |
| „Erweiterte Einstellungen“ (Ordner, Ports, Autostart aus) | nicht umgesetzt | Ports werden automatisch frei gewählt; feste Ordner halten Aktualisierung und Deinstallation einfach. Kann später ergänzt werden |
| eigener CI-Vertragstest gegen den Kern (Abschnitt 6) | durch die Lebenszyklus-CI abgedeckt, die den echten Kern baut, startet, anmeldet und den Agenten verbinden lässt | Ein gebrochener Vertrag lässt diese Läufe scheitern; ein zweiter Test prüfte dasselbe |
| CI mit Testmodell und Streaming-Antwort (Abschnitt 7) | nicht umgesetzt; CI endet bei „Agent verbunden“ | Modelllaufzeit und Antwort testet die Kern-CI; im Installer bleibt es Teil der manuellen Abnahme (ABNAHME 2.5) |
| Pfade mit Umlauten in der CI | CI prüft Pfade mit Leerzeichen und Klammern, Umlaute nicht | offen: Prüfung bei der Abnahme (Benutzerordner mit Umlaut, ABNAHME 1.5) |

