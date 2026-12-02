# Mitarbeit

Strukturüberblick: `ARCHITECTURE.md`. Begriffe: `GLOSSAR.md`. Jede Regel unten ist mit Zahlen oder Befehlen prüfbar.

## Build & Test

Vor jedem Commit müssen alle Befehle sauber durchlaufen:

```
gofmt -l .                                   # Ausgabe leer
go vet ./...
go test -race -count=1 ./...
go build ./cmd/ki-basis
node --check <geänderte .js-Datei>
node scripts/dashboard_scaling_test.cjs
node scripts/dashboard_stream_test.cjs
```

## Go-Stil

- Zeilen ≤ 140 Zeichen.
- Funktionen ≤ 60 Zeilen, HTTP-Handler ≤ 40 Zeilen; Längeres in benannte Schritte zerlegen.
- Dateien ≤ 400 Zeilen; eine Datei = ein Thema.
- Eine Leerzeile zwischen Top-Level-Deklarationen.
- Struct-Literale mit mehr als 3 Feldern mehrzeilig.
- Keine veränderlichen Paketvariablen; Test-Seams als Feld oder Option.
- Jede Konstante an genau einer Stelle (Grenzen in `management`, nicht kopieren).

## Fehler

- Mit Kontext wrappen: `fmt.Errorf("load settings: %w", err)`; vergleichen mit `errors.Is/As`.
- Nach außen (HTTP, Report) nur feste `snake_case`-Codes, nie Rohtext von Engine oder Upstream.
- Kein `panic` außer bei unmöglichen Zuständen (z. B. Ausfall von `crypto/rand`).

## Logging

- Nur `log/slog`, Schlüssel `snake_case`, Meldung englisch.
- Verboten: Prompt- und Antwortinhalte, API-Keys, Tokens, Private Keys, Pfade mit Benutzernamen, Upstream-Bodies.
- Erlaubt: IDs, Codes, Zahlen, Hashes.
- `slog.Error` nur, wenn ein Betreiber handeln muss.

## Benennung & Paketgrenzen

- Code englisch; Domänenbegriffe nach `GLOSSAR.md` (Zentrale = `central`, Knoten = `node`, Freigabe = `grant`).
- Abhängigkeitsrichtung wie in `ARCHITECTURE.md`; `management` (Wire) importiert nichts Internes.
- `cmd/ki-basis` enthält nur Flag-Parsing und Aufrufe, keine neuen HTTP-Handler oder Geschäftslogik.
- Wire-Felder nur additiv mit `omitempty`, nie umbenennen.

## Tests

- Tabellengetrieben mit `t.Run(name, ...)`; `t.Parallel()` wo zustandsfrei.
- Kein `time.Sleep` zur Ordnung: Kanäle, `sync.WaitGroup`, injizierte Uhr oder `waitFor(t, cond)` mit Deadline.
- Stabil unter `-race -count=1`; kein Netzwerkzugriff nach außen (`httptest`).
- Jede Fehlerbehebung bekommt einen Regressionstest; Wire-Kompatibilität mit Fixtures in `testdata/`.

## Kommentare

1. **Warum, nie Was.** Der Code zeigt das Was durch Namen.
   - Schlecht: `internal/pool/queue.go:222` (erzählt `add`/`remove`/`take` nach).
   - Gut: `internal/tunnel/tunnel.go:188-191` (erklärt, warum kein Header-Timeout gesetzt wird).
2. **Maximal 3 Zeilen**, Ziel 1 Zeile. Längere Algorithmen gehören in `ARCHITECTURE.md`; der Kommentar verweist mit einem Satz.
   - Schlecht: `internal/pool/queue.go:349-363` (15 Zeilen Algorithmus an `dispatchLocked`).
   - Gut: `// Fairness-Reihenfolge und Reservierung: siehe ARCHITECTURE.md, Queue-Algorithmus.`
3. **Doc-Kommentar auf jedem exportierten Bezeichner**: 1 bis 2 Sätze, beginnt mit dem Namen. Paketkommentar: 1 Satz zur Verantwortung.
   - Schlecht: `internal/gateway/gateway.go:25` (`Auditor` ohne Doc).
   - Gut: `// ValidID reports whether id is a safe node identifier.`
4. **Keine Historie** („früher“, „ersetzt“, Commit-Bezüge); das gehört in Git und `CHANGELOG.md`.
   - Schlecht: `internal/agent/models.go:69` (`it replaces the former positional arguments`).
   - Gut: `// stateUpdate carries one report state change.`
5. **Nicht offensichtlicher Code braucht ein Warum**: Sicherheitsprüfung, Magic Number, Reihenfolge-Abhängigkeit, Lock-Regel.
   - Schlecht: `internal/control/admin.go:113` (Literal `"catalog-gemma4-q4_0-v1"` ohne Begründung).
   - Gut: `// p.mu must be held.` an `dispatchLocked`.
6. **Falsche Kommentare sind Bugs.** Bei jeder Änderung den benachbarten Kommentar prüfen.
   - Schlecht: `internal/engine/auto.go:16` (Kapazität „from config“, sie kommt aus der Freigabe).
   - Gut: Kommentar im selben Commit wie der Code angepasst.
7. **Lieber eine benannte Hilfsfunktion als ein Blockkommentar.**
   - Schlecht: `internal/agent/models.go:51` (`// profiles[0]` erzählt das Was).
   - Gut: `validateNode(n)` statt Kommentar über einem Validierungsblock.

## Arbeitspakete

- Vor Abschluss: `gofmt -l .` leer, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./cmd/ki-basis`, `node --check` auf jede geänderte `.js`-Datei, `node scripts/dashboard_scaling_test.cjs`, `node scripts/dashboard_stream_test.cjs`.
- Wire-Kompatibilität: JSON-Feldnamen von `management.*`, `tunnel.Task`, `control.Bundle`, `/internal/*`, `/admin/*` ändern sich nie; neue Felder nur additiv mit `omitempty`. Bereits enrollte, ältere Agenten müssen gegen die neue Zentrale weiterlaufen.
- Bestehende Installationen: `config.json` (mit `DisallowUnknownFields`), `catalog.local.json`, `agent.json`/`settings.json` und `gateway.db` (Schema ≤ 3) laden unverändert. Nie neue Felder in `config.json` schreiben.
- Sicherheit: keine Kundeninhalte (Prompts, Antworten, Keys, Tokens, Private Keys) in Logs, Audit oder Fehlern; nach außen feste Fehlercodes; Dateien mit Geheimnissen `0600`, Verzeichnisse `0700`; Downloads nur per HTTPS und nur von Allowlist-Hosts.
- Kommentare: Warum statt Was, ≤ 3 Zeilen, Doc-Kommentar auf jedem hinzugefügten oder angefassten exportierten Bezeichner.
- Keine erzeugten Binaries committen; nicht pushen. Abschlussbericht: was geändert, welche Tests, ggf. „Doku-Notiz“ (deutscher Nutzertext).
