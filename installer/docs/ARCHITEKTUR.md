# Architektur des Installers

Dieses Dokument beschreibt den Ist-Stand und **warum** er so gebaut ist. Den
Weg dorthin und die noch offenen Pakete beschreibt der
[Implementierungsplan](IMPLEMENTIERUNGSPLAN.md).

## Grundsätze

1. **Getrennt vom Kern.** `installer/` ist ein eigenes Go-Modul
   (`localaiserver/installer`). Es importiert nichts aus dem Kernmodul
   `localaiserver`. CI prüft das mit `go list -deps`. Mit dem Kern spricht der
   Installer nur über Befehlszeile, Dateilayout und HTTP-Schnittstellen.
2. **Skripte so dünn wie möglich.** Shell und PowerShell erledigen nur, was Go
   nicht kann, nämlich Go selbst beschaffen. Jede weitere Logik liegt in
   getestetem Go-Code.
3. **Eine Quelle der Wahrheit.** Jede Festlegung steht an genau einer Stelle:
   - unterstützte Plattformen: `internal/platform`
   - gepinnte Go-Version: `bootstrap/toolchain.txt`
   - gepinnte KI-Laufzeit: `internal/engine/manifest.json`
   - Build-Umgebung: `internal/gobuild/settings.go`
   - Installationsorte: `internal/install/layout.go`
   - Texte der Oberfläche: `internal/wizard`

   Wo Skripte etwas wiederholen müssen, prüfen Tests den Gleichlauf.
4. **Nichts ungeprüft ausführen.**
   - Go-Toolchain und llama.cpp werden gegen SHA-256-Prüfsummen aus dem
     Repository geprüft, nur über HTTPS (auch bei Weiterleitungen).
   - Archive werden defensiv entpackt.
   - Go-Module kommen nur über `proxy.golang.org` und werden über
     `sum.golang.org` und `go.sum` geprüft.
5. **Keine Admin-Rechte, keine systemweiten Änderungen.** Alles wird pro
   Benutzer installiert.
6. **Nichts halb Fertiges.**
   - Eine neue Installation wird neben der alten aufgebaut und erst
     vollständig eingetauscht.
   - Ein Fehlschlag lässt die vorherige Installation unberührt.
   - `install.json` wird als letzter Schritt geschrieben.

## Ablauf

```
Doppelklick auf Startdatei            KI-Basis installieren (….command/.sh/.cmd)
  └─ bootstrap-unix.sh / bootstrap-windows.ps1
       Go laden → SHA-256 prüfen → Installer bauen → starten
  └─ cmd/installer  (Browseroberfläche, Fortschritt auch in der Konsole)
       1. Vorbereiten (automatisch)
            Kern, Windows-Programmstart und Linux-Agenten bauen → <Cache>/staging
            Rechner prüfen (Speicher, Platte, GPU) → Bewertung anzeigen
       2. Warten auf „Jetzt installieren“
       3. Installieren
            KI-Laufzeit: Kandidaten nach Hardware (Metal → CUDA → Vulkan → CPU),
              laden, prüfen, entpacken, mit --version starten → staging/runtime
            Programme: staging + Installer → <Root>.new → atomar nach <Root>
            Verknüpfungen: Startmenü/Desktop + „Installierte Apps“ (Windows),
              Anwendungsmenü (Linux), App-Bundle (macOS)
            Abschluss: install.json schreiben, Arbeitsdateien löschen
       4. „KI-Basis öffnen“ startet das installierte Programm

Deinstallieren: <Programmordner>/ki-basis-installer -uninstall
       Bestätigen (Daten behalten ist Standard) → Verknüpfungen, Programme,
       optional Daten, Arbeitsdateien entfernen
```

Der Installer läuft im Vordergrund des Fortschrittsfensters. Wird das Fenster
geschlossen, endet auch die Installation. Das ist ein bewusst einfaches,
vorhersehbares Verhalten ohne Hintergrundprozesse, die man suchen müsste.

## Pakete

Abhängigkeiten zeigen nur von oben nach unten:

| Schicht | Paket | Verantwortung |
|---|---|---|
| Programm | `cmd/installer` | Optionen, Modi (Installieren/Deinstallieren, interaktiv/unbeaufsichtigt), Dialogschleife, Konsolenausgabe |
| Dialog | `internal/wizard` | Zustandsautomaten der beiden Dialoge, alle Texte, beschreibt jeden Zustand als `webui.View` |
| Ablauf | `internal/setup` | Macht aus den Bausteinen die sichtbaren Schritte |
| Oberfläche | `internal/webui` | Generische lokale Browseroberfläche, Zugriffsschutz |
| Bausteine | `internal/bundle` | *Was* gebaut wird (Komponenten, Zielpfade) |
| | `internal/gobuild` | *Wie* gebaut wird: Toolchain-Aufruf, hermetische Umgebung |
| | `internal/engine` | llama.cpp-Manifest, Auswahl nach Hardware, Installation mit Rückfall auf CPU |
| | `internal/hardware` | Messen (je Betriebssystem) und Bewerten (reine Logik) |
| | `internal/install` | Installationsorte, atomares Platzieren, Verknüpfungen, Registry, Entfernen, Starten |
| | `internal/download` | HTTPS-Download mit Größen- und Prüfsummenprüfung |
| | `internal/archive` | Sicheres Entpacken von zip und tar.gz |
| | `internal/source` | Prüfung des heruntergeladenen Quellbaums |
| Grundlagen | `internal/progress` | Thread-sicherer Zustand der Schritte |
| | `internal/platform` | Unterstützte OS/Architektur-Paare |
| | `internal/toolchainlock` | Format von `bootstrap/toolchain.txt` |
| | `internal/browser` | Standardbrowser öffnen |
| Werkzeuge | `tools/pintoolchain` | Go-Lock-Datei aus der offiziellen go.dev-Liste erzeugen |
| | `tools/pinengine` | llama.cpp-Manifest aus den GitHub-Release-Prüfsummen erzeugen und prüfen |

Schnittstellen werden beim Verbraucher definiert: `bundle.Builder`,
`bundle.Reporter`, `setup.Reporter` und `webui.Session`. Dadurch sind
Dialoge, Ablauf und Oberfläche ohne echte Builds oder Downloads testbar.

Betriebssystem-spezifischer Code steht nur in Dateien mit Plattform-Suffix
(`*_windows.go`, `*_darwin.go`, `*_linux.go`). Die übrigen Pakete sind
plattformneutral.

## Die generische Oberfläche

Die Seite (`webui/assets`) kennt weder Texte noch Abläufe:

1. Sie fragt `GET /api/view` ab und stellt das Ergebnis dar: Titel,
   Zusammenfassung, Bewertungen, Schritte, Ankreuzfelder und Knöpfe.
2. Ein Klick schickt `POST /api/action` mit den Ankreuzfeldern.

Alle Abläufe und deutschen Texte stehen damit in Go
(`internal/wizard`), an einer Stelle und testbar. Ein neuer Dialog braucht
kein weiteres JavaScript. Abschnitte werden nur bei Änderung neu aufgebaut,
damit die Abfrage jede Sekunde nicht den Tastaturfokus stiehlt.

## Sicherheitsmodell der Browseroberfläche

- **Erreichbarkeit:** nur `127.0.0.1` auf einem zufälligen Port.
- **Zugangscode:** ein Code mit 256 Bit je Lauf. Er steht im URL-Fragment
  (`#token=…`), das der Browser nie an Server sendet und das deshalb in keinem
  Log und keinem Referer landet.
- **Anfragen:**
  - Die API erwartet den Code als `Authorization`-Header. Fremde Webseiten
    können den Browser nicht dazu bringen, ihn mitzusenden (kein Cookie, also
    kein CSRF).
  - Aktionen gibt es nur als POST, mit strikt geprüftem JSON.
- **Host-Prüfung:** Nur `127.0.0.1:<port>` wird akzeptiert. Das verhindert
  DNS-Rebinding.
- **Seite:** strikte Content-Security-Policy (nur eigene Dateien, kein
  Inline-Skript), Texte nur über `textContent`.

## Hermetischer Build

`gobuild.Settings` überschreibt jede Umgebungsvariable, die beeinflusst, was
gebaut wird oder woher Quellcode kommt:

- `GOFLAGS`, `GOPROXY`, `GOSUMDB`, `GOPRIVATE`, `GOEXPERIMENT` usw.
- `GOENV=off`: Die Go-Konfigurationsdatei des Nutzers wird ignoriert.
- `GOTOOLCHAIN=local`: kein Wechsel zu einer anderen, ungeprüften Toolchain.

HTTPS-Proxy-Einstellungen bleiben erhalten. `-trimpath` hält lokale Pfade aus
den Programmen heraus. `-modcacherw` sorgt dafür, dass der Cache später
gelöscht werden kann.

## Kopplung an den Kern

Der Installer verlässt sich nur auf diese Verträge des Kerns:

- `ki-basis` ohne Argumente öffnet die Verwaltungsoberfläche im Browser.
  Das ist das Ziel der Verknüpfungen.
- Der Kern findet `agents/linux-<arch>/ki-basis` und
  `runtime/llama-server[.exe]` neben seiner eigenen Programmdatei
  (`remote_setup.go`, `agentui.go`).
- Er setzt den Bibliothekspfad der Laufzeit selbst
  (`internal/agent/environment.go`).
- Seine Daten liegen in `os.UserConfigDir()/KI-Basis`. Die Deinstallation
  lässt sie standardmäßig stehen.

## Bewusste Entscheidungen

| Entscheidung | Grund |
|---|---|
| Programme werden aus dem Quellcode gebaut, nicht heruntergeladen. | Installiert wird genau der heruntergeladene Stand. Selbst gebaute Dateien tragen kein Quarantäne-Kennzeichen, deshalb blockieren Gatekeeper und SmartScreen sie nicht. |
| Immer die gepinnte Go-Version, auch wenn Go installiert ist. | Reproduzierbar: Jeder Nutzer baut mit derselben, geprüften Toolchain. |
| `toolchain.txt` ist zeilenbasiert statt JSON. | `sh` und PowerShell lesen es ohne Zusatzwerkzeuge. |
| llama.cpp-Manifest wird eingebettet (`go:embed`). | Der Installer nutzt genau das Manifest seines Quellbaums. Es gibt keine Datei, die zur Laufzeit fehlen oder verändert sein könnte. |
| Prüfsummen von llama.cpp stammen aus GitHubs Release-Digests. Die CI vergleicht sie wöchentlich und bei jeder Änderung. | Niemand tippt Prüfsummen ab. Eine nachträgliche Änderung eines Release-Archivs fällt auf. |
| Neueste `bNNNN`-Version statt GitHubs „latest“. | llama.cpp veröffentlicht auch Releases ohne Builds und markiert jede Build-Version als Vorabversion. |
| CUDA 12 statt CUDA 13. | Läuft mit Treibern seit 2022 und auf älteren GPUs, die CUDA 13 nicht mehr unterstützt. |
| GPU-Varianten werden probeweise gestartet, mit Rückfall auf CPU. | Fehlende Vulkan-Lader oder Treiber führen so nicht zu einer kaputten Installation. Ein erfolgreicher Start beweist aber noch keine GPU-Beschleunigung. Das zeigt sich erst mit einem Modell im Kern. |
| Die Hardware-Prüfung berät, sie sperrt nicht. | Auch ein schwacher Rechner ist als Verwaltung für andere Server sinnvoll. Die Modellgröße ist eine dokumentierte Schätzung, weil der Kernkatalog sie erst online auflöst. |
| Pfade von Verknüpfungen werden aus dem Layout abgeleitet, nicht in `install.json` gespeichert. | Eine abgebrochene Installation lässt sich vollständig entfernen. Eine veränderte Datei kann die Deinstallation nicht auf fremde Dateien lenken. |
| Windows: Verknüpfungen über WScript.Shell (PowerShell), Pfade als Umgebungsvariablen, PowerShell mit absolutem Pfad. | Standardweg ohne Zusatzbibliothek. Kein Einschleusen über Sonderzeichen in Pfaden, kein Unterschieben eines fremden `powershell.exe`. |
| Windows: Der Uninstaller entfernt seinen eigenen Ordner über einen kurz verzögerten, versteckten Prozess. | Windows kann eine laufende Programmdatei nicht löschen, und „Installierte Apps“ startet den Uninstaller genau dort. |
| macOS: Deinstallieren durch Papierkorb. Kein eigener Uninstaller im Menü. | Das ist die Mac-Konvention. Außerhalb des Bundles legt der Installer nichts an. Die Daten bleiben, wie bei Mac-Apps üblich. |
| Programmnamen unterscheiden sich nie nur in Groß-/Kleinschreibung (`ki-basis.exe` vs. `KI-Basis-Manager.exe`); ein Test erzwingt das. | Windows und macOS ignorieren Groß-/Kleinschreibung. `KI-Basis.exe` hatte `ki-basis.exe` überschrieben, gefunden durch den Windows-Lebenszyklus-Test. |
| Autostart erst mit dem Launcher (Paket 5). | Sein Ziel ist der Hintergrund-Wächter. Ein Autostart auf etwas anderes müsste später umgebaut werden. |
| Mac-Startdatei ist `.command`, keine `.app`. | Eine nicht signierte `.app` startet durch *App Translocation* aus einem Zufallspfad und fände den Quellcode nicht. |
| Windows-Bootstrap: sichtbare Konsole, `curl.exe` und `tar.exe`, UTF-8 mit BOM. | Robuster als ein eigener PowerShell-Fortschrittsdialog. Beide Werkzeuge sind seit Windows 10 1803 enthalten. PowerShell 5.1 braucht das BOM für Umlaute. |
| `.gitattributes` setzt Zeilenenden pro Dateityp. | „Download ZIP“ entsteht per `git archive`, das diese Attribute anwendet. |

## Tests

- **`go test ./...`:** Einheiten- und Integrationstests, darunter
  - echte Builds mit der lokalen Go-Toolchain,
  - eine Laufzeit-Installation mit selbst gebautem Test-`llama-server` über
    einen lokalen HTTPS-Server (inklusive Rückfall und manipulierter
    Downloads),
  - Angriffsfälle beim Entpacken,
  - Zustandsautomaten der Dialoge,
  - Zugriffsschutz der Oberfläche,
  - Prüfung der eingecheckten Manifeste und des Gleichlaufs mit den
    Skripten.
- **CI `Installer`** (Linux, macOS, Windows):
  - `go vet`, Tests mit Race-Detector, Unabhängigkeit vom Kern
  - ShellCheck und PSScriptAnalyzer
  - **Lebenszyklus:** `git archive` (= „Download ZIP“) → Entpacken mit
    Systemwerkzeug → Startdatei → Installation mit echten Downloads →
    Prüfung von Programmen, Laufzeit, Verknüpfungen, Registry bzw.
    App-Bundle → Deinstallation → Prüfung, dass nichts zurückbleibt
- **CI `Installer engine pin`:** Das llama.cpp-Manifest muss weiterhin
  den GitHub-Releases entsprechen (bei Änderungen und wöchentlich).

## Wartung

Im Ordner `installer`:

```sh
go run ./tools/pintoolchain -version go1.X.Y   # Go-Version wechseln
go run ./tools/pinengine -list                 # verfügbare llama.cpp-Releases
go run ./tools/pinengine -release bNNNN        # llama.cpp-Version wechseln
go run ./tools/pinengine -check                # Manifest gegen GitHub prüfen
```

Den Diff prüfen und committen. CI testet danach den ganzen Lebenszyklus mit
genau diesen Versionen. Ohne direkten GitHub-Zugriff erzeugt der Workflow
„Installer engine pin“ das Manifest. Er lässt sich manuell mit einer
Release-Nummer starten und gibt das Ergebnis im Log und als Artefakt aus.
