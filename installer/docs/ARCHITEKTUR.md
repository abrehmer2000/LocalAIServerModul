# Architektur des Installers

Dieses Dokument beschreibt den Ist-Stand und **warum** er so gebaut ist. Den
Weg dorthin und die noch offenen Pakete beschreibt der
[Implementierungsplan](IMPLEMENTIERUNGSPLAN.md).

## Grundsätze

1. **Getrennt vom Kern.** `installer/` ist ein eigenes Go-Modul
   (`localaiserver/installer`). Es importiert nichts aus dem Kernmodul
   `localaiserver`. CI prüft das mit `go list -deps`. Mit dem Kern spricht der
   Installer nur über Befehlszeile, Dateilayout und HTTP-Schnittstellen. Diese
   Kopplung steht in genau einem Paket (`internal/core`).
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
            Kern, Launcher und Linux-Agenten bauen → <Cache>/staging
            Rechner prüfen (Speicher, Platte, GPU) → Bewertung anzeigen
       2. Rolle wählen („Alles auf diesem Rechner“ / „Mit Zentrale verbinden“),
          „Jetzt installieren“ bzw. „Jetzt aktualisieren“
       3. Installieren
            Einrichtung prüfen: Rollenwechsel, der eine bestehende Anmeldung
              brechen würde, wird abgelehnt, bevor sich etwas ändert
            KI-Laufzeit: Kandidaten nach Hardware (Metal → CUDA → Vulkan → CPU),
              laden, prüfen, sicher entpacken (os.Root), mit --version
              starten → staging/runtime
            Laufendes KI-Basis beenden (Aktualisierung, Neuinstallation)
            Daten sichern (nur Aktualisierung; ohne Modelldateien)
            Programme: staging + Installer → <Root>.new → atomar nach <Root>,
              die bisherige Version bleibt als <Root>.previous
            Verknüpfungen: Startmenü/Desktop + „Installierte Apps“ (Windows),
              Anwendungsmenü (Linux), App-Bundle + Deinstallations-App (macOS)
            Zentrale: vorübergehend starten (freie Ports, 3000/8443 bevorzugt)
            Agent: POST /admin/enroll → agent-bootstrap → dessen Agent beenden
              (beide entfallen in der Rolle „Mit Zentrale verbinden“)
            Starten: launcher.json, Autostart, Wächter starten, warten bis die
              Zentrale den Agenten als verbunden meldet bzw. die Agent-Oberfläche antwortet
            Abschluss: <Root>.previous verwerfen, alte Sicherungen ausdünnen,
              install.json schreiben, Arbeitsdateien löschen
          Fehler nach dem Austausch der Programme bei einer Aktualisierung:
            Rückweg = KI-Basis beenden, <Root>.previous und Datensicherung
            zurück, KI-Basis wieder starten, falls es lief
          Fehler davor (z. B. Datensicherung): nichts wurde ersetzt; lief
            KI-Basis, wird es wieder gestartet
       4. „KI-Basis öffnen“ startet den Launcher

Launcher (Verknüpfungen, App):   Wächter starten falls nötig → Zentrale bzw.
                                 Agent-Oberfläche angemeldet öffnen
Launcher --background (Autostart): Zentrale + Agent überwachen, nach Absturz neu starten

Deinstallieren: <Programmordner>/ki-basis-installer -uninstall
       Bestätigen (Daten behalten ist Standard) → KI-Basis beenden →
       Verknüpfungen und Autostart, Programme, optional Daten,
       Arbeitsdateien entfernen
```

Der Installer läuft im Vordergrund des Fortschrittsfensters. Wird das Fenster
geschlossen, endet auch die Installation. Das ist ein bewusst einfaches,
vorhersehbares Verhalten ohne Hintergrundprozesse, die man suchen müsste.
Ohne Fenster gestartet (Deinstallation aus dem Menü) beendet sich der
Installer, wenn die Seite 30 Minuten nicht mehr abgefragt wurde und gerade
nichts läuft.

## Pakete

Abhängigkeiten zeigen nur von oben nach unten:

| Schicht | Paket | Verantwortung |
|---|---|---|
| Programm | `cmd/installer` | Optionen, Modi (Installieren/Deinstallieren, interaktiv/unbeaufsichtigt), Dialogschleife, Konsolenausgabe |
| | `cmd/launcher` | Öffnen (Doppelklick), Hintergrundbetrieb (Autostart), Status |
| Dialog | `internal/wizard` | Zustandsautomaten der beiden Dialoge, alle Texte, beschreibt jeden Zustand als `webui.View` |
| Ablauf | `internal/setup` | Macht aus den Bausteinen die sichtbaren Schritte: Rollen (`local.go`), Aktualisieren und Rückweg (`update.go`), Deinstallation (`removal.go`) |
| Betrieb | `internal/launcher` | Wächter, Neustart nach Absturz, Einzelinstanz-Sperre, lokale Steuerschnittstelle, Öffnen |
| Oberfläche | `internal/webui` | Generische lokale Browseroberfläche, Zugriffsschutz |
| Bausteine | `internal/bundle` | *Was* gebaut wird (Komponenten, Zielpfade) |
| | `internal/gobuild` | *Wie* gebaut wird: Toolchain-Aufruf, hermetische Umgebung |
| | `internal/engine` | llama.cpp-Manifest, Auswahl nach Hardware, Installation mit Rückfall auf CPU |
| | `internal/hardware` | Messen (je Betriebssystem) und Bewerten (reine Logik) |
| | `internal/install` | Installationsorte, atomares Platzieren, Verknüpfungen, Autostart, Registry, Entfernen, Starten |
| | `internal/core` | **Einzige Kopplung an den Kern:** Befehlszeilen, Datendateien, Admin-API, Agent-Sitzung |
| | `internal/proc` | Prozessgruppen ohne Fenster, geordnetes Beenden, losgelöster Start, Windows-Job-Objekt |
| | `internal/download` | HTTPS-Download mit Größen- und Prüfsummenprüfung |
| | `internal/archive` | Sicheres Entpacken von zip und tar.gz |
| | `internal/source` | Prüfung des heruntergeladenen Quellbaums |
| Grundlagen | `internal/progress` | Thread-sicherer Zustand der Schritte |
| | `internal/platform` | Unterstützte OS/Architektur-Paare |
| | `internal/toolchainlock` | Format von `bootstrap/toolchain.txt` |
| | `internal/browser` | Standardbrowser öffnen |
| | `internal/poll` | Warten auf eine Bedingung mit Zeitlimit |
| | `internal/notice` | Native Fehlermeldung, wenn keine Konsole da ist |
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
   Zusammenfassung, Bewertungen, Auswahlgruppen, Ankreuzfelder, Knöpfe und
   Schritte.
2. Ein Klick schickt `POST /api/action` mit Auswahl und Ankreuzfeldern.

Entscheidungen stehen vor der Schrittliste, damit sie ohne Scrollen sichtbar
sind. Schritte, die für die gewählte Rolle nicht gelten, heißen „entfällt“.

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

Alle Verträge mit dem Kern sind in `internal/core` gebündelt. Ändert der Kern
einen davon, ist nur dieses Paket betroffen:

- **Befehlszeile:**
  - `quickstart --dir --port --gateway-port`. Der Gateway-Port gilt nur beim
    Anlegen; danach steht er in `config.json`.
  - `agent-ui --dir --open-browser=false --quiet-setup`
  - `agent-bootstrap --dir --bundle`. Prüft vorab, verbraucht den Code und
    startet danach selbst einen Agenten.
- **Dateien der Zentrale:**
  - `config.json` (`keys[].sha256`, `listen`)
  - `access.json`, `admin-access.json`, `new-api-key.json` (`key`), in der
    Reihenfolge des Kerns
  - `pki/ca.crt`
- **Dateien des Agenten:**
  - `agent.json`: Nur `identity.node.id` wird gelesen. Die Datei enthält
    auch den privaten Schlüssel.
  - `.ui-session.json` (`url`, `token`)
- **HTTP:**
  - `POST /admin/enroll` und `GET /admin/overview` (`devices[].report`) mit
    Admin-Schlüssel und `X-User-ID`
  - `/setup/status` und `/setup/quit` des Agenten mit `X-Setup-Token`
  - Browser-Anmeldung per `#access=<base64url({"key","user"})>`
- **Programmordner:** Der Kern findet `agents/linux-<arch>/ki-basis` und
  `runtime/llama-server[.exe]` neben seiner eigenen Programmdatei und setzt
  den Bibliothekspfad der Laufzeit selbst.
- **Daten:** `os.UserConfigDir()/KI-Basis` mit `Zentrale/` und `agent/` (die
  Standardordner des Kerns). Die Deinstallation lässt sie standardmäßig
  stehen.

**Kernkorrektur:** `agent-bootstrap` hat unter Windows
`runtime/llama-server.exe` nicht gefunden. Es prüft jetzt dieselben Kandidaten
wie `agent-ui`. Das ist ein Fehler des Kerns gewesen, kein Installer-Code.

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
| Programmnamen unterscheiden sich nie nur in Groß-/Kleinschreibung (`ki-basis.exe` vs. `KI-Basis-Manager.exe`); ein Test erzwingt das. | Windows und macOS ignorieren Groß-/Kleinschreibung. `KI-Basis.exe` hatte `ki-basis.exe` überschrieben, gefunden durch den Windows-Lebenszyklus-Test. |
| Der Wächter startet nach einem Absturz (Exit ≠ 0) neu, mit wachsender Wartezeit bis 60 s. Nach einem geordneten Ende (Exit 0) startet er nicht neu. | Eindeutig, ohne Zeit-Heuristiken. Ein bewusstes Beenden in der Oberfläche wird respektiert. |
| Einzelinstanz über eine Datei-Sperre des Betriebssystems (`flock`/`LockFileEx`). | Wird bei jedem Prozessende freigegeben, auch nach einem Absturz. Autostart und Doppelklick können sich nicht doppeln. |
| Steuerung über einen lokalen Endpunkt mit Zugangscode in einer Datei, die nur der Nutzer lesen kann. | Plattformneutral, ohne PID-Dateien oder Signale an möglicherweise fremde Prozesse. Unter Unix setzt der Installer die Rechte 0600; unter Windows hat das keine Wirkung, dort schützen die Zugriffsrechte des Benutzerordners `%APPDATA%`. Antwortet der Endpunkt nicht, unterscheidet die Einzelinstanz-Sperre einen abgestürzten Wächter (Sperre frei: läuft nicht) von einem hängenden (Sperre gehalten: Fehler statt „läuft nicht“). |
| Windows: Der Wächter steckt sich und damit alle Kindprozesse in ein Job-Objekt mit „kill on close“. | Kein verwaister `llama-server`, egal wie der Wächter endet. Unter Unix leisten das eigene Prozessgruppen. |
| Windows beendet Zentrale und Agent hart, Unix mit `SIGTERM` und 15 s Frist. | Windows hat für versteckte Konsolenprogramme keinen geordneten Weg. SQLite übersteht das, weil es atomar schreibt. |
| Die Standardausgabe der Zentrale wird verworfen, nur Fehler kommen ins Log (`<Daten>/logs`, je Datei auf 1 MB begrenzt). | `quickstart` gibt den Admin-Schlüssel auf der Standardausgabe aus. |
| Die Installation endet erst, wenn die Zentrale den Agenten als verbunden meldet. | „Alles auf diesem Rechner“ ist dann nachweislich eingerichtet, nicht nur gestartet. |
| Der Agent, den `agent-bootstrap` startet, wird über seine eigene Beenden-Schnittstelle gestoppt. Gewartet wird, bis er wirklich beendet ist. | Sonst sähe der Agent des Wächters ihn noch laufen, endete sofort mit Exit 0 und bliebe unbeaufsichtigt. |
| Jede Einrichtung ist wiederholbar: Ports, Zentrale und Anmeldung werden wiederverwendet, belegte Namen nummeriert. | Neuinstallation und Wiederholung nach einem Fehler sind sicher. |
| Für Go-Aufrufe zeigen `HOME`, `XDG_CONFIG_HOME` und `APPDATA` in den Cache. Unter Windows gilt das nur für den Go-Aufruf selbst. | Die Go-Toolchain schreibt Telemetrie-Zähler in den Benutzer-Konfigurationsordner. Der Installer selbst muss die echten Ordner sehen. |
| Autostart: LaunchAgent (macOS), XDG-Autostart (Linux), `HKCU\…\Run` (Windows). | Die jeweils vorgesehenen Wege pro Benutzer, ohne Admin-Rechte. XDG statt systemd, weil es auf allen Desktops gleich funktioniert. |
| macOS: eigene App „KI-Basis deinstallieren“. | Der Papierkorb allein ließe Hintergrundprozesse und LaunchAgent zurück. |
| Zwei Rollen statt drei: „Alles auf diesem Rechner“ und „Mit einer bestehenden Zentrale verbinden“. Die zweite deckt auch „andere Server verwalten“ ab. | Der Kern hat für Verbinden und SSH-Einrichtung genau eine Oberfläche (`agent-ui`). Zwei Rollen, die dieselbe Seite öffnen, wären künstlich. |
| Rollenwechsel, die die Verbindung brechen würden, werden mit Erklärung abgelehnt. | „Alles auf diesem Rechner“ mit einem fremd angemeldeten Agenten würde nie verbunden melden. Die Agent-Rolle mit einem Agenten der eigenen Zentrale verlöre seine Zentrale. |
| Aktualisieren = dieselbe Startdatei. Bestehende Installation und Rolle werden erkannt. | Ein Weg für alles; keine zweite Update-Mechanik. |
| Die Datensicherung entsteht bei gestoppten Diensten und ohne Modelldateien. Der konfigurierte Modellordner kommt aus `settings.json` des Agenten. | Konsistente SQLite-Dateien. Modelle sind mehrere GB groß und lassen sich neu laden. Ein verlegter Modellordner bleibt unberührt. |
| Die bisherige Programmversion bleibt bis zum Abschluss als `.previous`. Der Rückweg stellt Programme **und** Daten wieder her. | Die neue Version kann Daten schon verändert haben. Nur beides zusammen ergibt einen sicheren Rückweg ohne ungetestetes Daten-Downgrade. |
| Das Rückweg-Ergebnis erreicht den Dialog über eine Verhaltensschnittstelle (`UserHint()`), nicht über einen Fehlertyp aus `setup`. | `wizard` bleibt unabhängig von `setup`. Die Abhängigkeiten zeigen weiter nur nach unten. |
| Go-Telemetrie wird in der umgeleiteten Konfiguration abgeschaltet (`go telemetry off`). | Sonst startet die Toolchain einen Hintergrundprozess, der nach dem Aufräumen wieder Dateien anlegt. |
| Mac-Startdatei ist `.command`, keine `.app`. | Eine nicht signierte `.app` startet durch *App Translocation* aus einem Zufallspfad und fände den Quellcode nicht. |
| Windows-Bootstrap: sichtbare Konsole, `curl.exe` und `tar.exe`, UTF-8 mit BOM. | Robuster als ein eigener PowerShell-Fortschrittsdialog. Beide Werkzeuge sind seit Windows 10 1803 enthalten. PowerShell 5.1 braucht das BOM für Umlaute. |
| `.gitattributes` setzt Zeilenenden pro Dateityp. | „Download ZIP“ entsteht per `git archive`, das diese Attribute anwendet. |

## Tests

- **`go test ./...`:** Einheiten- und Integrationstests, darunter
  - echte Builds mit der lokalen Go-Toolchain,
  - eine Laufzeit-Installation mit selbst gebautem Test-`llama-server` über
    einen lokalen HTTPS-Server (inklusive Rückfall und manipulierter
    Downloads),
  - Angriffsfälle beim Entpacken (auch über verkettete symbolische Links),
  - Wiederherstellung nach Fehlern (Rollenkonflikt vor jeder Änderung,
    Neustart der vorherigen Installation nach einem frühen Fehler),
  - Zustandsautomaten der Dialoge,
  - Zugriffsschutz der Oberfläche,
  - Prüfung der eingecheckten Manifeste und des Gleichlaufs mit den
    Skripten.
- **CI `Installer`** (Linux, macOS, Windows):
  - `go vet`, Tests mit Race-Detector, Unabhängigkeit vom Kern
  - ShellCheck und PSScriptAnalyzer
  - **Lebenszyklus:**
    1. `git archive` (= „Download ZIP“), Entpacken mit Systemwerkzeug,
       Startdatei.
    2. Installation mit echten Downloads und echter Zentrale samt
       Agent-Anmeldung.
    3. Prüfung: Programme, Laufzeit, Verknüpfungen, Autostart, Registry bzw.
       App-Bundle, Wächter mit zwei laufenden Diensten.
    4. Aktualisierung über die laufende Installation, danach Prüfung von
       Datensicherung und Diensten.
    5. Deinstallation, danach Prüfung, dass kein Prozess mehr läuft und
       nichts zurückbleibt.
  - **Rolle „Mit Zentrale verbinden“** (Linux, macOS, Windows): nur der Agent läuft; nach
    der Deinstallation samt Daten bleibt nichts zurück.
- **Manuell:** die Checkliste in [ABNAHME.md](ABNAHME.md) für alles, was
  CI-Maschinen nicht können (Sicherheitsabfragen, GPU, Neustart, echtes
  Modell).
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
