# Betriebshandbuch

Für Betreiber, die von einem einzelnen CPU-Server zu mehreren Knoten mit GPUs wachsen. Begriffe: [GLOSSAR.md](GLOSSAR.md). Fehlercodes: [FEHLERCODES.md](FEHLERCODES.md). Einrichtungsdetails: [DASHBOARD-SETUP.md](DASHBOARD-SETUP.md), [AGENT-SETUP.md](AGENT-SETUP.md).

## Von einer CPU zu vielen GPUs

### Stufe 1: ein CPU-Server

Zentrale und erster Agent laufen auf demselben Rechner:

```sh
./ki-basis quickstart --dir ./Daten --open-browser
```

Das Dashboard öffnet sich auf `http://127.0.0.1:3000`. Unter **Server hinzufügen** einen Namen vergeben, die HTTPS-Adresse der Zentrale eintragen, Verbindungsdatei herunterladen und im lokalen Agentenfenster (`ki-basis agent-ui`, Port 3100) importieren; dann „Herunterladen und starten“ mit Ausführung **CPU**. Für ein Modell auf reiner CPU eignen sich die kleinen Katalogeinträge (`gemma-4-e2b`, `gemma-4-e4b`); die Mindestanforderungen zeigt das Dashboard.

Der automatische Plan wählt auf CPU `physische Kerne / 4` Slots (mindestens 1, höchstens 4) mit 16384 Token Kontext pro Slot (weniger bei knappem RAM, siehe [Automatische Profile](#automatische-profile)). Hinweise:

- Der erste Claude-Code-Aufruf kann auf CPU **mehrere Minuten** dauern, weil der große System-Prompt verarbeitet werden muss. `timeout_seconds` (Standard 900) muss dafür reichen; auf CPU höher setzen.
- Die **Freigabe** (Feld „Gleichzeitige Anfragen auf diesem Server“, Standard 1) begrenzt die Slots. Soll der Agent mehr als einen Slot nutzen, beim Anmelden die gewünschte Zahl eintragen.

### Stufe 2: weitere CPU-Agenten

Jeder weitere Rechner bekommt über **Server hinzufügen** eine eigene Verbindungsdatei. Wichtig:

- **Gleicher Modellalias und gleiche Revision** wie der erste Knoten; das Dashboard übernimmt beides bei Replikaten. Eine abweichende Revision wird abgelehnt (`node_or_revision_conflict`).
- Jeder Knoten braucht eine eindeutige Knoten-ID.
- Die Zentrale verteilt Anfragen nach Last, gemessenem Tempo und Unterhaltungs-Affinität. Eine Unterhaltung bleibt nach Möglichkeit auf einem Knoten, damit der Prompt-Cache wirkt.
- Agenten im Modus „ausgehend“ brauchen keinen eingehenden Port; sie müssen nur die Zentrale per HTTPS erreichen. Die Zentrale muss vom Agent aus erreichbar sein und ihr Zertifikat muss die verwendete Adresse enthalten (`init-tls --host`).

### Stufe 3: ein GPU-Agent

Neuer Agent mit GPU: Treiber und passende `llama-server`-Laufzeit (CUDA, ROCm, Vulkan, Metal) müssen installiert sein; die Anwendung installiert keine Treiber. Erkannt werden NVIDIA über `nvidia-smi`, AMD über `rocm-smi` und Apple Silicon (Metal, 70 % des RAM als nutzbarer Speicher).

- **Freigabe beim Anmelden ausreichend hoch setzen**, z. B. 8 oder 16. Der Agent meldet seine Slots aus VRAM und Modell; die Zentrale kappt sie auf die Freigabe. Eine Freigabe von 1 nutzt auch eine große GPU nur mit einem Slot. Nachträglich lässt sich die Freigabe nicht ändern; ein neuer Knoten mit neuer ID ist nötig.
- Nach dem Start im Dashboard „Slots × Kontext“, Backend und VRAM prüfen. Weicht das Profil ab, Slots und Kontext in den Start-Einstellungen überschreiben (Kontext 8k bis 128k).
- Für Claude Code sind mindestens 32768 Token pro Slot nötig.

### Stufe 4: GPUs hinzufügen oder entfernen

Der Agent liest die Hardware alle 60 Sekunden neu ein. Eine Änderung gilt erst, wenn **zwei aufeinanderfolgende Messungen** dasselbe neue Ergebnis liefern (Hysterese); ein einzelner fehlgeschlagener `nvidia-smi`-Aufruf löst nichts aus. Wird kein einziger GPU mehr erkannt, während eine GPU-Engine läuft, bleibt die Engine unberührt und der Agent warnt im Log.

Ändern sich Backend, Zahl der Instanzen oder die Slots des automatischen Profils, startet der Agent die Engine **einmal** mit dem neuen Profil neu. Das gilt nur für den automatischen GPU-Modus (nicht bei Ausführung „CPU“). Laufende Anfragen dieses Knotens werden dabei unterbrochen; Hardware daher außerhalb der Spitzenzeiten ändern.

Die Aufteilung auf mehrere GPUs:

- **Eine Instanz pro GPU**, wenn mindestens zwei GPUs mit steuerbarem Backend (CUDA oder ROCm) vorhanden sind und das Modell plus 1,5 GiB Reserve in die **kleinste** GPU passt. Jede Instanz wird für ihre GPU dimensioniert (`--device CUDA<i>` beziehungsweise `ROCm<i>`).
- Sonst **eine Instanz über alle GPUs** (`--fit`): Das gilt bei einer GPU, bei Vulkan/Metal und wenn das Modell nicht in die kleinste GPU passt.
- **Ports**: Instanz *i* lauscht auf Engine-Port + *i* (loopback). Standard-Engine-Port: 8081 im direkten CLI-Betrieb, **8082** im Agentenfenster (Dashboard-Modus). Bei 4 GPUs im Dashboard-Modus sind also 8082 bis 8085 belegt. Sind diese Ports durch einen fremden Prozess belegt, meldet der Agent `external_engine_running`; die Ports einer manuell gestarteten statischen Engine dürfen deshalb nicht in diesem Bereich liegen.
- **Verteilung**: Der Agent verteilt Anfragen lokal auf die Instanzen (Affinität, sonst geringste relative Last). Fällt eine Instanz aus, laufen die übrigen weiter; die gemeldete Instanzzahl sinkt.
- **Meldung**: Slots werden über alle Instanzen summiert, der Kontext pro Slot ist das Minimum der Instanzen.
- Die **Freigabe** muss die Summe aller Slots abdecken (Instanzen × Slots je Instanz); ein darüber hinausgehender Teil wird gekappt.

### Stufe 5: Kapazität, Freigabe, Slots

| Größe | Wer legt sie fest | Bedeutung |
|---|---|---|
| Freigabe | Administrator beim Anmelden (`--capacity`, 1 bis 128) | Obergrenze |
| Slots | Agent (automatisch oder Überschreibung im Dashboard; 1 bis 64) | tatsächlich gestartete parallele Plätze |
| Kapazität | Zentrale: `min(gemeldete Slots, Freigabe)` | Zahl gleichzeitig vergebener Anfragen |

Bei statischen Knoten gilt der Konfigurationswert `capacity`; die Zentrale kennt dort den Kontext nicht und kann nicht nach Kontext routen. Jeder Wechsel der Kapazität steht im Audit als `node.capacity_changed`.

**Gleiche Revision je Alias**: Alle Knoten eines Alias, auch gemischte CPU- und GPU-Knoten, tragen dieselbe `revision`. Ändern Sie Modell, Quantisierung oder Engine-Version, vergeben Sie eine neue Revision und stellen Sie alle Knoten um. Der Wechsel ist nicht schrittweise möglich, weil die Zentrale eine abweichende Revision ablehnt; für eine Umstellung ohne Ausfall einen neuen Alias verwenden.

## Automatische Profile

Der Plan wird einmal pro Start aus der Hardware berechnet. Alle Werte sind der Code-Stand von `internal/engine/auto.go`.

| Fall | Slots | Kontext pro Slot |
|---|---|---|
| Nur CPU (oder Ausführung „CPU“) | `Kerne / 4`, mindestens 1, höchstens 4 | 16384 |
| GPU, Modell passt (`VRAM − Modell − 1,5 GiB ≥ 0`), Modellmetadaten unbekannt | `frei / 2 GiB`, mindestens 1, höchstens 16 | 32768 |
| GPU, Modell passt, GGUF-Metadaten lesbar | so viele Slots (bis 16) mit 32768 Token, wie der KV-Cache in den freien Speicher passt; sonst weniger Slots, dann weniger Kontext (mindestens 8192) | 32768 oder weniger |
| GPU, Modell größer als VRAM | 2 (`--fit` lagert in den RAM aus, MoE-Experten zuerst) | 16384 |
| Im RAM betriebene Fälle mit `RAM < Modell + 2 GiB` | 1, Markierung „Speicher knapp“ | 8192 |

Weitere Regeln:

- Mit lesbaren GGUF-Metadaten ist der Kontext auf den Trainingskontext des Modells begrenzt. Der KV-Bedarf je Token ist `2 × Layer × KV-Köpfe × Kopfdimension × Bytes je Element`; der KV-Typ ist `q8_0` (34 Byte je 32 Elemente), bei Kopfdimensionen, die nicht durch 32 teilbar sind, `f16`.
- Auf CPU reserviert der Plan 2 GiB RAM für System und Engine.
- Die Freigabe begrenzt die automatischen Slots; Überschreibungen im Dashboard gelten für Slots und Kontext pro Slot einer Instanz (Slots 1 bis 64, Kontext 512 bis 131072; der Gesamtkontext ist auf 1 048 576 Token begrenzt).
- Die Zahl der Instanzen bei mehreren GPUs steht unter [Stufe 4](#stufe-4-gpus-hinzufügen-oder-entfernen). Eine Freigabe wird auf die Instanzen verteilt (aufgerundet).
- Sehr kleine Kontextwerte unter 512 sind nicht erlaubt.

### Kontext pro Slot und Speicher

Gesamtkontext = Slots × Kontext pro Slot. Der KV-Cache wächst linear mit diesem Gesamtkontext. Mit `--kv-unified` teilen sich die Slots einen gemeinsamen Pool: Der garantierte Wert pro Slot ist `Gesamtkontext / Slots`, ein einzelner Slot darf bei freiem Pool mehr nutzen.

- Claude Code braucht mindestens 32768 pro Slot.
- Zu hoher Kontext führt zu `engine_out_of_memory` oder einem verkleinerten Profil („Speicher knapp – Profil reduziert“).
- Die Zentrale schätzt Prompt-Tokens aus den Zeichen der Anfrage und wählt nur Knoten, deren Kontext pro Slot ausreicht. Passt der Prompt nirgends, antwortet sie mit 400 `context_too_large`.

## Überwachung

### Dashboard

Das Dashboard aktualisiert sich bei sichtbarem Tab alle 10 Sekunden. Je Knoten zeigt es: Backend, GPU, RAM, VRAM, Slots × Kontext, Aktiv/Kapazität, Wartend, Tempo (Token/s), Engine-Version, Zustand (Bereit, Nicht verfügbar, Statisch konfiguriert) sowie die Hinweise „Speicher knapp – Profil reduziert“ und „N Instanzen (pro GPU)“.

**Skalierungshinweis** je Modell: Auslastung, Zahl wartender Anfragen, bereite Server von gesamt. Der Hinweis „Anfragen warten – ein weiterer Server … würde die Wartezeit senken“ erscheint, wenn bei drei aufeinanderfolgenden Aktualisierungen (etwa 30 Sekunden) Anfragen warteten oder die Auslastung mindestens 80 % betrug. „Kein Server … bereit“ erscheint, wenn kein Knoten bereit ist. Als bereit zählen nur Agenten; statische Knoten werden als „Statisch konfiguriert“ gezeigt und nicht mitgezählt.

Dieselben Daten liefert `GET /v1/status` (mit Key und `X-User-ID`; je Knoten `id`, `model`, `capacity`, `active`, `state`, `ctx_per_slot`, `queued`, `tokens_per_second`, `consecutive_failures`). `queued` ist je Modell identisch und darf nicht über Knoten summiert werden. `/healthz` zeigt nur, dass der HTTP-Prozess läuft.

### Audit

Wichtige Ereignisse: `gateway.started`, `inference.accepted`, `inference.completed`, `inference.failed`, `request.rejected` (Ergebnis zeigt den Code, z. B. `model_busy`), `node.joined`, `node.readiness_changed`, `node.lease_expired`, `node.capacity_changed`, `node.revoked`, `node.certificate_renewed`, `model.state_changed`, `admin.key_created`. Prüfen und exportieren:

```sh
./ki-basis audit-verify --config config.local.json
./ki-basis audit-export --config config.local.json > audit.jsonl
```

`sequence` und `head_hash` regelmäßig außerhalb der Zentrale sichern. Das Audit enthält keine Inhalte.

### Logs

Zentrale und Agent schreiben strukturierte Logs auf stderr (Systemd-Journal oder Dienstprotokoll). **Die Ausgabe von `llama-server` wird absichtlich nicht protokolliert**, weil sie Prompts enthalten kann. Stattdessen wertet der Agent sie lokal nach bekannten Fragmenten aus und meldet einen festen Diagnosecode (`engine_too_old`, `engine_out_of_memory`, `model_load_failed`, `engine_failed`, …, siehe [FEHLERCODES.md](FEHLERCODES.md)). Zur Ursachenanalyse die Engine mit denselben Parametern von Hand starten; die Argumente stehen im Agent-Log nicht vollständig, aber `engine starting` nennt Instanzen, Slots, Kontext pro Slot und KV-Typ.

### Zeit (NTP)

Auf allen Rechnern Zeitsynchronisation (NTP/chrony/Windows Time) betreiben. Zertifikate haben feste Gültigkeitszeiträume (Gerätezertifikat 90 Tage, erneuert ab 30 Tagen Restlaufzeit; Gateway-Zertifikat 1 Jahr; Installations-CA 10 Jahre), und der Beginn der Gültigkeit liegt nur fünf Minuten vor der Ausstellung. Eine falsch gehende Uhr lässt mTLS-Verbindungen scheitern. Lease (20 Sekunden), Wartezeiten und Audit-Zeitstempel sind zeitabhängig.

### Ports und Firewall

| Verbindung | Port | Richtung |
|---|---|---|
| Clients und Agenten (ausgehend) zur Zentrale | `listen` der Konfiguration; Beispiele 8080 (HTTP, nur Loopback) und 8443 (TLS) | eingehend an der Zentrale |
| Zentrale zu direktem Agenten | `agent run --listen`, Standard 127.0.0.1:8091; für Netzbetrieb z. B. `0.0.0.0:8091` | eingehend am Agent, nur von der Zentrale zulassen |
| Agent im Modus „ausgehend“ | keiner | nur ausgehendes HTTPS zur Zentrale |
| Engine | Engine-Port + Instanz (8081 CLI, 8082 Agentenfenster) | nur Loopback, nie freigeben |
| Dashboard lokal | 3000 (`quickstart`/`web-preview`) | Loopback |
| Agentenfenster | 3100 | Loopback |
| Modell-Download | ausgehend HTTPS zu Hugging Face | vom Agent |

Ein Listener außerhalb von Loopback erfordert TLS (`tls_cert`, `tls_key`); sonst startet die Zentrale nicht. Ein vorgeschalteter Proxy muss TLS bis zur Zentrale durchreichen, weil die Agenten per Geräte-mTLS arbeiten.

### Sicherung

Die Zentrale hält ihren Zustand im Datenverzeichnis: Konfiguration, `pki/`, die SQLite-Datenbank (mit WAL-Dateien) und optional `catalog.local.json`. Sicherung über das Dashboard (**Zentrale sichern**, enthält Konfiguration, PKI und eine konsistente Datenbank, nur für Administratoren) oder bei beendeter Zentrale als Kopie des gesamten Verzeichnisses. Agenten sichern ihre Identität (`agent.json`, enthält den privaten Geräteschlüssel) separat; eine Identität darf nie auf zwei Rechnern gleichzeitig laufen. Modelldateien werden nicht gesichert; sie lassen sich neu laden. Archive enthalten Geheimnisse und sind unverschlüsselt. Wiederherstellung: [SETUP-ASSISTENT.md](SETUP-ASSISTENT.md#sicherung-und-wiederherstellung).

## Last und Warteschlange im Betrieb

- Zu viele 429: Slots oder Knoten ergänzen; `queue_max_per_key` erhöhen, wenn viele Nutzer denselben Key teilen; `queue_wait_seconds` verlängern, wenn Clients länger warten dürfen (höchstens `timeout_seconds`).
- Batch-Werkzeuge mit `X-Priority: background` senden lassen ([README.md](README.md#claude-code-anbinden)).
- Ein Knoten mit wenig Kontext bedient nur kurze Prompts; lange Prompts warten dann auf passende Knoten.
- Widerruf (`node-revoke` oder Dashboard) wirkt bei der nächsten Zuweisung, auch wenn er per CLI von außen erfolgt. Laufende Antworten dürfen zu Ende laufen.

## Monitoring (/admin/metrics)

`GET /admin/metrics` liefert Prometheus-Text (`text/plain; version=0.0.4`). Zugriff nur mit Admin-Key (`Authorization: Bearer ...`) und, wie bei allen Admin-Routen, einem `X-User-ID`-Header. Die Zähler liegen im Speicher und beginnen nach einem Neustart bei 0. Es gibt keine Nutzer-IDs, Key-IDs oder Inhalte; `model` stammt aus der Konfiguration (sonst `other`).

- `kibasis_requests_total{model,endpoint,status_class,outcome}`: beendete Anfragen (`endpoint` = chat oder messages)
- `kibasis_request_duration_seconds{model}` (Histogramm), `kibasis_queue_wait_seconds{model}` (Histogramm: Wartezeit bis zum Slot)
- `kibasis_tokens_total{model,kind=prompt|completion}`
- `kibasis_node_capacity`, `kibasis_node_active`, `kibasis_node_state{state}`, `kibasis_node_tokens_per_second` je `{node,model}`; `kibasis_queue_waiting{model}`

Zeit für mehr Server: `kibasis_queue_waiting` oft über 0, `kibasis_queue_wait_seconds` wächst, `outcome="model_busy"` (429) nimmt zu, `kibasis_node_active` liegt dauerhaft bei `kibasis_node_capacity`.

```yaml
scrape_configs:
  - job_name: ki-basis
    scheme: https
    metrics_path: /admin/metrics
    authorization: { type: Bearer, credentials_file: /etc/prometheus/ki-basis-admin.token }
    http_headers: { X-User-ID: { values: [prometheus] } }   # Prometheus >= 2.55
    static_configs: [{ targets: ["gateway.example:8443"] }]
```
