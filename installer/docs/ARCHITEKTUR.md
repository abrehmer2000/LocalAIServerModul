# Architektur des Installers

Dieses Dokument beschreibt den Ist-Stand und **warum** er so gebaut ist. Den
Weg dorthin und die noch offenen Pakete beschreibt der
[Implementierungsplan](IMPLEMENTIERUNGSPLAN.md).

## Grundsätze

1. **Getrennt vom Kern.** `installer/` ist ein eigenes Go-Modul
   (`localaiserver/installer`). Es importiert nichts aus dem Kernmodul
   `localaiserver`. CI prüft das mit `go list -deps`. Der Installer spricht
   mit dem Kern nur über dessen Befehlszeile und HTTP-Schnittstellen.
2. **Skripte so dünn wie möglich.** Shell und PowerShell erledigen nur, was Go
   nicht kann, nämlich Go selbst beschaffen. Jede weitere Logik liegt in
   getestetem Go-Code.
3. **Eine Quelle der Wahrheit.** Unterstützte Plattformen
   (`internal/platform`), die gepinnte Go-Version (`bootstrap/toolchain.txt`)
   und die Build-Umgebung (`internal/gobuild/settings.go`) sind je an genau
   einer Stelle definiert. Wo Skripte sie wiederholen müssen, prüfen Tests den
   Gleichlauf.
4. **Nichts ungeprüft ausführen.** Die Go-Toolchain wird gegen eine
   SHA-256-Prüfsumme aus dem Repository geprüft. Module kommen nur über
   `proxy.golang.org` und werden über `sum.golang.org` und `go.sum` geprüft.
5. **Keine Admin-Rechte, keine systemweiten Änderungen.**

## Ablauf

```
Doppelklick auf Startdatei            KI-Basis installieren (….command/.sh/.cmd)
  └─ bootstrap-unix.sh / bootstrap-windows.ps1
       1. Plattform erkennen, Cache-Ordner wählen
       2. toolchain.txt lesen → Go laden → SHA-256 prüfen → entpacken (atomar)
       3. Installer mit dieser Toolchain bauen (hermetische Umgebung)
       4. Installer starten: -source <Repo> -go <go> -cache <Cache>
  └─ cmd/installer
       Quellbaum prüfen (internal/source)
       Fortschritt im Browser (internal/webui) + Konsole
       Kern + Linux-Agenten bauen (internal/bundle → internal/gobuild)
       → <Cache>/staging/ (gleiche Struktur wie der spätere Programmordner)
```

Der Installer läuft im Vordergrund des Fortschrittsfensters. Wird das Fenster
geschlossen, endet auch die Installation. Das ist ein bewusst einfaches,
vorhersehbares Verhalten ohne Hintergrund-Prozesse, die man suchen müsste.

## Pakete

| Paket | Verantwortung | Hängt ab von |
|---|---|---|
| `cmd/installer` | Verdrahtung: Optionen, Ablauf, interaktiv/unbeaufsichtigt, Konsolenausgabe | allen unten |
| `internal/bundle` | *Was* gebaut wird (Komponenten, Zielpfade) und in welcher Reihenfolge | gobuild, platform, progress, source |
| `internal/gobuild` | *Wie* gebaut wird: Toolchain-Aufruf, hermetische Umgebung, Fehlerausgabe | platform |
| `internal/webui` | Lokale Browseroberfläche, Zugriffsschutz | progress |
| `internal/progress` | Thread-sicherer Zustand der Schritte | – |
| `internal/source` | Prüfung des heruntergeladenen Quellbaums | – |
| `internal/toolchainlock` | Format von `bootstrap/toolchain.txt` | platform |
| `internal/platform` | Unterstützte OS/Architektur-Paare | – |
| `internal/browser` | Standardbrowser öffnen | – |
| `tools/pintoolchain` | Entwicklerwerkzeug: Lock-Datei aus go.dev erzeugen | toolchainlock |

Abhängigkeiten zeigen nur nach unten. Schnittstellen werden beim Verbraucher
definiert (`bundle.Builder`, `bundle.Reporter`, `webui.StateSource`). Dadurch
sind `bundle` und `webui` ohne echte Builds testbar.

## Sicherheitsmodell der Browseroberfläche

- **Erreichbarkeit:** nur `127.0.0.1` auf einem zufälligen Port.
- **Zugangscode:** ein Code mit 256 Bit je Lauf. Er steht im URL-Fragment
  (`#token=…`), das der Browser nie an Server sendet und das deshalb in keinem
  Log und keinem Referer landet.
- **Anfragen:** Die API erwartet den Code als `Authorization`-Header.
  Fremde Webseiten können den Browser nicht dazu bringen, ihn mitzusenden
  (kein Cookie, also kein CSRF).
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

## Bewusste Entscheidungen

| Entscheidung | Grund |
|---|---|
| Programme werden aus dem Quellcode gebaut, nicht heruntergeladen. | Installiert wird genau der heruntergeladene Stand, auch von Entwicklungszweigen. Es braucht keinen Release-Prozess und keine Binärdateien in Git. Selbst gebaute Dateien tragen kein Quarantäne-Kennzeichen, deshalb blockieren Gatekeeper und SmartScreen sie nicht. |
| Immer die gepinnte Go-Version, auch wenn Go installiert ist. | Reproduzierbar: Jeder Nutzer baut mit derselben, geprüften Toolchain. |
| `toolchain.txt` ist zeilenbasiert statt JSON. | `sh` und PowerShell lesen es ohne Zusatzwerkzeuge (kein `jq`). |
| Mac-Startdatei ist `.command`, keine `.app`. | Eine nicht signierte `.app` startet durch *App Translocation* aus einem Zufallspfad und fände den Quellcode nicht. |
| Windows: sichtbares Konsolenfenster statt eigenem Fortschrittsdialog. | Ein WinForms-Dialog bräuchte Threading in PowerShell und wäre fehleranfällig. Die Konsole verhält sich wie auf dem Mac. |
| Windows nutzt `curl.exe` und `tar.exe`. | Beide sind seit Windows 10 1803 enthalten und deutlich schneller als `Invoke-WebRequest` und `Expand-Archive`. Sie arbeiten genauso wie die Unix-Werkzeuge. |
| Linux-Startdatei ist `.sh`, keine `.desktop`. | Aktuelle Dateimanager starten `.desktop`-Dateien außerhalb fester Ordner nicht. Ein ausführbares Skript funktioniert überall. Ohne Terminal öffnet es sich selbst in einem Terminalfenster. |
| `.gitattributes` setzt Zeilenenden pro Dateityp. | „Download ZIP“ entsteht per `git archive`, das diese Attribute anwendet. So bekommen `.cmd`/`.ps1` CRLF und `.sh`/`.command` LF, unabhängig von den Einstellungen der Entwickler. |
| `bootstrap-windows.ps1` ist UTF-8 mit BOM. | Windows PowerShell 5.1 liest Dateien ohne BOM als ANSI und würde Umlaute zerstören. |
| Der Launcher existiert noch nicht. | Er wird erst mit seiner Funktion gebaut (Paket 5). Ein leeres Programm wäre toter Code. |

## Tests

- **`go test ./...`:** Einheiten- und Integrationstests, darunter echte Builds
  mit der lokalen Go-Toolchain. Weitere Tests prüfen, dass die eingecheckte
  `toolchain.txt` gültig ist, dass die Skripte dieselbe Build-Umgebung setzen
  und dass dieses Repository als Quellbaum erkannt wird.
- **CI `Installer`** (Linux, macOS, Windows):
  - `go vet` und Tests mit Race-Detector
  - Unabhängigkeit vom Kern
  - ShellCheck und PSScriptAnalyzer
  - Ende-zu-Ende-Lauf: `git archive` (wie „Download ZIP“) → Entpacken mit
    Systemwerkzeug in einen Pfad mit Leerzeichen und Klammern → Startdatei mit
    `-unattended` → gebaute Programme prüfen

## Wartung

Go-Version aktualisieren (im Ordner `installer`):

```sh
go run ./tools/pintoolchain                    # neueste stabile Version
go run ./tools/pintoolchain -version go1.X.Y   # bestimmte Version
```

Den Diff prüfen und committen. CI testet danach automatisch mit genau dieser
Version.
