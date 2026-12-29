# Architektur

KI-Basis verteilt lokale KI-Anfragen (OpenAI-/Anthropic-kompatibel) fair auf die Server einer Organisation. Die **Zentrale** nimmt Anfragen von Clients entgegen, prüft Schlüssel, ordnet sie in eine faire Warteschlange ein und leitet sie an einen **Agenten** weiter. Jeder Agent läuft auf einem GPU-/CPU-Server, startet dort `llama-server` und verbindet sich ausschließlich ausgehend mit der Zentrale. Es wird nie ein Prompt oder eine Antwort gespeichert; Audit enthält nur Metadaten.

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
| `cmd/ki-basis` | Flags, Aufruf der Startpfade, Setup-Oberfläche des Agenten | `agent`, `apikey`, `backup`, `catalog`, `central`, `config`, `control`, `pki`, `runtimes`, `store`, `webui` |
| `central` | ein Startpfad `central.Run`, Listener, Verdrahtung, Audit `gateway.started`/`stopped` | `apikey`, `catalog`, `config`, `control`, `gateway`, `pki`, `store`, `webui` |
| `agent` | Enrollment, Reconciler, lokaler Engine-Zugang | `catalog`, `config`, `engine`, `fetch`, `gguf`, `management`, `pki`, `runtimes`, `tunnel` |
| `gateway` | Authentifizierung, API-Dialekte, Weiterleitung | `config`, `event`, `management`, `pool`, `tunnel`, `webui` |
| `control` | Enrollment, Heartbeat, Plan, Admin-API | `backup`, `catalog`, `config`, `event`, `management`, `pki`, `pool`, `store`, `tunnel` |
| `pool` | faire Queue, Knotenwahl, Kapazität, Knotengesundheit | `config` |
| `store` | SQLite, Audit-Kette, Migrationen (Schema 4: `api_keys`, `settings`) | `config`, `event`, `management` |
| `apikey`, `backup` | Schlüsselerzeugung und -Hash; Sicherungsarchiv | nur Standardbibliothek |
| `tunnel` | Inferenz über agent-initiierte HTTPS-Requests | `management` |
| `engine` | llama-server-Kommandozeile und -Prozess | `management` |
| `runtimes`, `fetch` | Runtime-Allowlist, Download mit SHA-256-Prüfung | nur Standardbibliothek |
| `catalog` | Modell-Allowlist | `config`, `management` |
| `pki`, `gguf`, `event`, `management` | lokale CA und Zertifikate; GGUF-Header; Audit-Vertrag; Wire-Typen | nur Standardbibliothek |
| `config` | Betreiberkonfiguration | `management` |
| `webui` | Browser-Oberfläche (statische Dateien) | `catalog` |

Richtung: `cmd → central/agent → gateway/control → pool/store/engine/runtimes/fetch → management/event/config`. Untere Pakete importieren nie obere.

## Wo Zustand lebt

| Zustand | Ort |
|---|---|
| Audit-Kette, Geräte, Pläne, Pins | `store` (SQLite, eine Datei) |
| API-Keys, Settings | `store`, Tabellen `api_keys`, `settings` (Schema 4) |
| CA, Gateway-Zertifikat | `<dir>/pki/` (Dateien, 0600) |
| Statische Betreiberkonfiguration | `config.json` (optional, Dateimodus) |
| Agent-Identität und Einstellungen | Agent-Verzeichnis (`agent.json`, `settings.json`, Modelle) |
| Import-Reservierungen | `store`, Tabelle `import_leases` (Schema 10) |
| Reports, Leases (Heartbeat), Queue | nur im Speicher; geht beim Neustart verloren (gewollt) |

## Anfragepfad (6 Schritte)

1. **Auth**: Bearer-Key gegen die konfigurierten Keys prüfen; ungültig führt zu einem festen Fehlercode.
2. **Identität**: Besitzer des Keys bestimmen; `X-User-ID` ist höchstens ein pseudonymer Unter-Benutzer.
3. **Faire Queue**: `pool` reiht die Anfrage nach Klasse, Besitzer und Unter-Benutzer ein.
4. **Knotenwahl**: freier Knoten mit passendem Modell und ausreichendem Kontext.
5. **Weiterleiten**: direkt per HTTP oder über den `tunnel` zum Agenten; die Antwort wird durchgereicht (Streaming).
6. **Audit**: genau ein terminales Ereignis (Metadaten, nie Inhalte) in der Hash-Kette.

## Agent-Abgleich (Reconciler)

Die Zentrale liefert im Heartbeat einen Soll-Plan mit steigender Generation. Der Agent gleicht Ist gegen Soll ab, jeder Schritt ist idempotent: `ensureRuntime` → `ensureModel` → `ensureEngine`. Das Ergebnis geht als Report mit festem Statuscode zurück (z. B. `downloading`, `ready`; Fehlercodes in `FEHLERCODES.md`). Kapazitätsänderung oder neue Runtime sind nur neue Soll-Felder.

## Queue-Algorithmus

- Reihenfolge: Klasse Interactive vor Background, reihum über Schlüssel, FIFO je Schlüssel.
- Ein freier Slot geht an den ersten Wartenden, der auf einen aktuell freien Knoten passt.
- Wer nicht passt (z. B. Prompt braucht den einzigen Knoten mit großem Kontext), wird übersprungen, bleibt aber in der Queue; sein Skip-Zähler steigt.
- Anti-Starvation: Wer öfter als `reserveAfterSkips` übersprungen wurde oder länger als `reserveAfterAge()` wartet, gilt als reserviert.
- Ein nicht reservierter Wartender darf keinen Knoten nehmen, den ein reservierter Wartender gleicher oder höherer Klasse nutzen könnte; der Knoten bleibt frei, bis er den Reservierten bedient.
- Reservierte selbst unterliegen keiner Einschränkung.
- Die Mengen reservierter Knoten werden je Aufruf einmal gebaut und nur nach Vergabe an einen Reservierten neu berechnet.
- Fairness: Schlüssel reihum, danach Benutzer innerhalb eines Schlüssels; je Schlüssel höchstens `queue_max_per_key` Wartende pro Modell, weitere Anfragen erhalten `ErrQueueFull`, andere Schlüssel bleiben unberührt.
- Vergabe und Entfernen geschehen unter `p.mu`; Abbruch (`abandon`) prüft `granted` unter demselben Lock.

## Knotengesundheit

Allein `pool` wendet die Richtlinie an; das Gateway klassifiziert nur (`OutcomeOK`, `OutcomeNeutral`, `OutcomeFailure`) und führt keine Fehlerzähler.

- `OutcomeOK`: setzt den Zähler aufeinanderfolgender Fehler zurück.
- `OutcomeNeutral` (Client-Abbruch, Schreibfehler, 4xx, lokale Kapazitäts- oder Validierungsfehler): zählt weder für noch gegen den Knoten; eine halboffene Probe bleibt halboffen.
- `OutcomeFailure` (Transportfehler, Timeout, Stillstand, Upstream-5xx): nach `unhealthyAfter` Fehlern in Folge ist ein statischer Knoten für `unhealthyCooldown` nicht verfügbar und danach halboffen (eine Probe); ein dynamischer Knoten wird `failBackoff` lang übersprungen und ebenso neu geprüft. Weniger Fehler lösen kein Backoff aus.

## Kompatibilitätsregeln

- **Zentrale zuerst** aktualisieren; ein älterer Agent muss gegen die neue Zentrale weiterlaufen.
- **Tolerant Reader**: unbekannte Felder in Agent-Nachrichten werden ignoriert, unbekannte Status-, Fehler- und Backend-Codes als `unknown` bzw. leer behandelt (`normalizeReport`); alle Größen- und Bereichsgrenzen bleiben strikt.
- JSON-Felder von `management.*`, `tunnel.Task`, `control.Bundle`, `/internal/*`, `/admin/*` nie umbenennen; neue Felder nur additiv mit `omitempty`.
- `config.json`, `catalog.local.json`, `agent.json`, `settings.json` und `gateway.db` (Schema ≤ 4) müssen unverändert ladbar bleiben.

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
