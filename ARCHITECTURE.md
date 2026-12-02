# Architektur

KI-Basis verteilt lokale KI-Anfragen (OpenAI-/Anthropic-kompatibel) fair auf die Server einer Organisation. Die **Zentrale** nimmt Anfragen von Clients entgegen, prüft Schlüssel, ordnet sie in eine faire Warteschlange ein und leitet sie an einen **Agenten** weiter. Jeder Agent läuft auf einem GPU-/CPU-Server, startet dort `llama-server` und verbindet sich ausschließlich ausgehend mit der Zentrale. Es wird nie ein Prompt oder eine Antwort gespeichert; Audit enthält nur Metadaten.

Teile, die noch nicht umgesetzt sind, sind mit **Ziel (geplant)** markiert.

## Überblick

```mermaid
flowchart LR
  subgraph Clients
    CC[Claude Code]
    BT[Batch-Tool]
    OW[Open WebUI]
  end
  subgraph Zentrale["Zentrale (ein Prozess)"]
    UI[UI-Listener Loopback HTTP] --> ADM
    API[API-Listener TLS] --> GW[gateway]
    API --> ADM[Admin-API]
    API --> CTL[control]
    GW --> POOL[pool]
    CTL --> POOL
    GW --> ST[(store)]
    ADM --> ST
    CTL --> ST
  end
  subgraph Agent["Agent (je Server)"]
    REC[Reconciler] --> RT[runtimes]
    REC --> MOD[Modell]
    REC --> ENG[engine]
  end
  CC & BT & OW -->|Bearer-Key| API
  Agent -->|ausgehend, mTLS, Long-Poll| CTL
```

## Pakete

| Paket | Verantwortung | darf importieren |
|---|---|---|
| `cmd/ki-basis` | Flags, Aufruf der Startpfade, Setup-Oberfläche des Agenten | alle |
| `central` (Ziel, geplant) | ein Startpfad `central.Run`, Listener, PKI, Verdrahtung | `gateway`, `control`, `pool`, `store`, `pki`, `config`, `webui` |
| `agent` | Enrollment, Reconciler, lokaler Engine-Zugang | `engine`, `runtimes`, `fetch`, `catalog`, `management`, `pki` |
| `gateway` | Authentifizierung, API-Dialekte, Weiterleitung | `pool`, `tunnel`, `event`, `config`, `management` |
| `control` | Enrollment, Heartbeat, Plan, Admin-API | `pool`, `store`, `pki`, `management`, `event` |
| `pool` | faire Queue, Knotenwahl, Kapazität | `event`, `management` |
| `store` (heute `audit`) | SQLite, Audit-Kette, Migrationen | `event` |
| `tunnel` | Inferenz über agent-initiierte HTTPS-Requests | `management` |
| `engine` | llama-server-Kommandozeile und -Prozess | `management`, `gguf` |
| `runtimes`, `fetch` (Ziel, geplant) | Runtime-Allowlist, Download mit SHA-256-Prüfung | `management` |
| `catalog` | Modell-Allowlist | `management` |
| `pki` | lokale CA, Server- und Geräte-Zertifikate | nur Standardbibliothek |
| `gguf` | Metadaten-Header lesen | nur Standardbibliothek |
| `webui` | Browser-Oberfläche (statische Dateien) | nichts |
| `management`, `event`, `config` | Wire-Typen, Audit-Vertrag, Betreiberkonfiguration | nichts Internes (heute hängt `management` noch an `config`; Ziel: lösen) |

Richtung: `cmd → central/agent → gateway/control → pool/store/engine/runtimes/fetch → management/event/config`. Untere Pakete importieren nie obere.

## Wo Zustand lebt

| Zustand | Ort |
|---|---|
| Audit-Kette, Geräte, Pläne, Pins | `store` (SQLite, eine Datei) |
| API-Keys, Settings | `store`, Tabellen `api_keys`, `settings` (Ziel, geplant) |
| CA, Gateway-Zertifikat | `<dir>/pki/` (Dateien, 0600) |
| Statische Betreiberkonfiguration | `config.json` (optional, Dateimodus) |
| Agent-Identität und Einstellungen | Agent-Verzeichnis (`agent.json`, `settings.json`, Modelle) |
| Reports, Leases, Queue | nur im Speicher; geht beim Neustart verloren (gewollt) |

## Anfragepfad (6 Schritte)

1. **Auth**: Bearer-Key gegen die konfigurierten Keys prüfen; ungültig führt zu einem festen Fehlercode.
2. **Identität**: Besitzer des Keys bestimmen; `X-User-ID` ist höchstens ein pseudonymer Unter-Benutzer.
3. **Faire Queue**: `pool` reiht die Anfrage nach Klasse, Besitzer und Unter-Benutzer ein.
4. **Knotenwahl**: freier Knoten mit passendem Modell und ausreichendem Kontext.
5. **Weiterleiten**: direkt per HTTP oder über den `tunnel` zum Agenten; die Antwort wird durchgereicht (Streaming).
6. **Audit**: genau ein terminales Ereignis (Metadaten, nie Inhalte) in der Hash-Kette.

## Agent-Abgleich (Reconciler)

Die Zentrale liefert im Heartbeat einen Soll-Plan mit steigender Generation. Der Agent gleicht Ist gegen Soll ab, jeder Schritt ist idempotent: `ensureRuntime` (Ziel, geplant) → `ensureModel` → `ensureEngine`. Das Ergebnis geht als Report mit festem Statuscode zurück (z. B. `downloading`, `ready`; Fehlercodes in `FEHLERCODES.md`). Kapazitätsänderung oder neue Runtime sind nur neue Soll-Felder.

## Queue-Algorithmus

- Reihenfolge: Klasse Interactive vor Background, reihum über Schlüssel, FIFO je Schlüssel.
- Ein freier Slot geht an den ersten Wartenden, der auf einen aktuell freien Knoten passt.
- Wer nicht passt (z. B. Prompt braucht den einzigen Knoten mit großem Kontext), wird übersprungen, bleibt aber in der Queue; sein Skip-Zähler steigt.
- Anti-Starvation: Wer öfter als `reserveAfterSkips` übersprungen wurde oder länger als `reserveAfterAge()` wartet, gilt als reserviert.
- Ein nicht reservierter Wartender darf keinen Knoten nehmen, den ein reservierter Wartender gleicher oder höherer Klasse nutzen könnte; der Knoten bleibt frei, bis er den Reservierten bedient.
- Reservierte selbst unterliegen keiner Einschränkung.
- Die Mengen reservierter Knoten werden je Aufruf einmal gebaut und nur nach Vergabe an einen Reservierten neu berechnet.
- Vergabe und Entfernen geschehen unter `p.mu`; Abbruch (`abandon`) prüft `granted` unter demselben Lock.

## Kompatibilitätsregeln

- **Zentrale zuerst** aktualisieren; ein älterer Agent muss gegen die neue Zentrale weiterlaufen.
- **Tolerant Reader** (Ziel, geplant): unbekannte Felder in Agent-Nachrichten ignorieren, unbekannte Codes als `unknown` behandeln.
- JSON-Felder von `management.*`, `tunnel.Task`, `control.Bundle`, `/internal/*`, `/admin/*` nie umbenennen; neue Felder nur additiv mit `omitempty`.
- `config.json`, `catalog.local.json`, `agent.json`, `settings.json` und `gateway.db` (Schema ≤ 3) müssen unverändert ladbar bleiben.

## Verworfene Entscheidungen

| Idee | Grund der Ablehnung |
|---|---|
| ORM | wenige Tabellen; konkrete Repositories sind lesbarer und ohne Abhängigkeit |
| DI-Framework | ein Kompositionspunkt (`central.Run`) genügt |
| Plugin-System | keine zweite Implementierung in Sicht; Komplexität ohne Nutzen |
| React/Bundler | Lieferkette, CSP, Offline-Betrieb; ES-Module ohne Build-Schritt reichen |
| Electron | Größe und Wartung; Browser plus Dienst genügen |
| Tray-Icon | braucht CGO auf macOS/Linux; später neu bewerten |
| Spekulatives `engine.Backend`-Interface | erst bei der zweiten Runtime (vLLM), nicht vorher |
