# Änderungsprotokoll

Verhaltensänderungen seit Commit `84cc728` (Stand 01.12.2026). Das Umstellen einer bestehenden Installation beschreibt [UPGRADE.md](UPGRADE.md). Fehlerbedeutungen: [FEHLERCODES.md](FEHLERCODES.md). Begriffe: [GLOSSAR.md](GLOSSAR.md).

## Inkompatible oder spürbare Änderungen

- **`--context-size` gilt pro Slot** (`agent run`). Der Gesamtkontext der Engine ist Slots × Wert. Minimum 512, Maximum 131072. Vorher war es der Gesamtkontext, der sich auf die Slots verteilte.
- **Auslastung führt nicht mehr zu 503 `model_busy`**, sondern zu Warten in der Warteschlange. Ist sie voll oder die Wartezeit abgelaufen, antwortet das Gateway mit **429 `model_busy`** und `Retry-After: 5`.
- **Neue Standardwerte** (nur wirksam, wenn der Schlüssel in der Konfiguration fehlt oder 0 ist):

  | Schlüssel | früher | jetzt |
  |---|---|---|
  | `timeout_seconds` | 180 | 900 |
  | `max_body_bytes` | 1 MiB | 8 MiB |
  | `max_output_tokens` | 2048 | 32768 |

  Ausdrücklich gesetzte Werte, auch die der Beispieldateien `examples/config*.json`, behalten Vorrang.
- **Heartbeat-Berichte** der Agenten enthalten neue Felder und Fehlercodes. Eine Zentrale ohne diese Änderung lehnt sie ab; deshalb zuerst die Zentrale aktualisieren (siehe [UPGRADE.md](UPGRADE.md)).
- **llama.cpp ab Build b8000** (oder Version 1.0.0+) ist Voraussetzung. Der Laufzeit-Import lehnt ältere Archive mit `runtime_too_old` ab; ein Agent mit zu alter Engine meldet `engine_too_old`.
- **Widerruf wirkt sofort**, auch wenn er in einem anderen Prozess erfolgt (`node-revoke` per CLI): jede Knotenauswahl fragt den Datenbankstand ab, es gibt keinen Zwischenspeicher.
- **Engine-Schlüssel pro Start**: Der Agent startet llama-server bei jedem Start mit einem neuen zufälligen Schlüssel (`LLAMA_API_KEY` über die Umgebung, nicht über die Kommandozeile). Direkte Aufrufe des Loopback-Engine-Ports ohne diesen Schlüssel antworten mit 401. Eine extern gestartete llama-server-Instanz mit eigenem `--api-key` hinter dem Agent wird nicht unterstützt.
- **`/admin/metrics`** liefert Prometheus-Metriken (Anfragen, Dauer, Wartezeit, Tokens, Knoten); Beschreibung in [BETRIEB.md](BETRIEB.md#monitoring-adminmetrics).
- **Engine-Plan**: Ist nur der Kontext pro Slot fest vorgegeben, werden die Slots dafür neu berechnet (mindestens 1). Das Dashboard wählt „Automatisch“ vor; die Modellempfehlung erscheint nur als Hinweis (neu: Option 16k).

## Gateway und API

- **Faire Warteschlange** je Modell: Anfragen ohne freien Slot warten, statt sofort abgewiesen zu werden. Reihenfolge reihum über API-Keys, dann über `X-User-ID` des Keys; Anfragen derselben Gruppe FIFO. Anti-Verhungern: Wer mehr als 8-mal übergangen wurde oder länger als `min(10 s, queue_wait_seconds/4)` wartet, bekommt einen frei werdenden Knoten reserviert.
- Neue Konfiguration: `queue_max` (Standard 256), `queue_max_per_key` (Standard `min(queue_max, max(4, queue_max/2))`: eine Anwendung darf höchstens die halbe Warteschlange belegen), `queue_wait_seconds` (Standard `min(120, timeout_seconds)`, darf `timeout_seconds` nicht überschreiten).
- Bestehende Konfigurationen mit `timeout_seconds` unter 120 bleiben ladbar: die Standard-Wartezeit wird auf `timeout_seconds` begrenzt.
- **`X-Priority: background`**: Batch-Anfragen nutzen nur Kapazität, auf die keine interaktive Anfrage wartet.
- **Neue Fehler**: 429 `model_busy` (+ `Retry-After: 5`), 503 `model_unavailable` (+ `Retry-After: 30`, sofort, ohne Warten, auch für bereits wartende Anfragen, wenn das letzte Replikat ausfällt), 503 `shutting_down` (+ `Retry-After: 10`), 499 `client_cancelled`, 400 `context_too_large`, 400 `invalid_request` bei einer von der Engine abgelehnten Anfrage (vorher generisch 502), 503 `internal_error`.
- **Kontextbewusstes Routing**: Die Zentrale schätzt die Prompt-Tokens und wählt nur Knoten, deren Kontext pro Slot reicht; passt der Prompt nirgends, kommt 400 `context_too_large` statt eines Engine-Fehlers.
- **Routing nach Last und Tempo**, Affinität: Dieselbe Unterhaltung geht bevorzugt an denselben Knoten (Prompt-Cache). Der Hash `X-KI-Affinity` wird **nur an Agenten** gesendet, nie an statische Engines, und enthält keinen Inhalt. Ein Agent nutzt ihn auch, um eine Instanz zu wählen.
- **Statische Knoten**: nach 3 Fehlern in Folge 30 Sekunden `unavailable`, danach darf eine Testanfrage (`half-open`) den Knoten prüfen; nach einem fehlgeschlagenen Request wird jeder Knoten 5 Sekunden übergangen.
- **Stream-Leerlaufprüfung**: Kommen 60 Sekunden keine Daten vom Upstream, bricht der Stream mit `stream_interrupted` ab.
- **Geordnetes Beenden**: Beim Stopp (SIGTERM/Ctrl-C) werden wartende Anfragen mit 503 `shutting_down` beendet, laufende dürfen bis zu `timeout_seconds` (höchstens 10 Minuten) fertig werden.
- **`POST /v1/messages`** (Anthropic Messages API) für Claude Code, streamend und nicht streamend, über dieselbe Warteschlange. Nicht implementiert: `POST /v1/messages/count_tokens` (404). Akzeptiert und verworfen: `metadata`, `thinking`, `context_management`, `service_tier`, `top_k`. Bild- und Dokumentblöcke werden abgelehnt (auch verschachtelt); die Prüfung der Felder ist streng.
- **Tool-Calling** in `/v1/chat/completions` (`tools`, `tool_choice`, `parallel_tool_calls`, Rollen `tool`, `tool_calls` in Assistentennachrichten) und in `/v1/messages` (`tool_use`, `tool_result`).
- `chat_template_kwargs.enable_thinking` wird in `/v1/chat/completions` akzeptiert.
- Fehlerantworten auf `/v1/messages` folgen dem Anthropic-Format (siehe [FEHLERCODES.md](FEHLERCODES.md)).
- Audit: neues Ereignis `node.capacity_changed` (Ergebnis `slots=<n>`), wenn sich die gemeldeten Slots eines Knotens ändern; Client-Abbrüche werden erfasst.

## Agent und Engine

- **Automatische Profile**: Aus RAM, VRAM, physischen Kernen und Modellgröße berechnet der Agent Slots und Kontext pro Slot; die Tabelle steht in [BETRIEB.md](BETRIEB.md#automatische-profile). Betreiber können Slots und Kontext im Dashboard überschreiben.
- **Engine-Startparameter** (fest, ohne Shell): `--kv-unified`, `-fa on`, KV-Cache `q8_0` (`f16`, wenn die Kopfdimension nicht durch 32 teilbar ist), `--fit on` (GPU) beziehungsweise `--n-gpu-layers 0 --fit off` (CPU), `--threads`/`--threads-batch` = physische Kerne, `--jinja`, `--metrics`, optional `--n-cpu-moe` und `--device`.
- **KV-Typ und Kontext aus der GGUF-Datei**: Der Agent liest die Modellmetadaten, schätzt damit den KV-Bedarf je Token, begrenzt den Kontext auf den Trainingskontext des Modells und passt Slots und Kontext in den freien Speicher ein.
- **Mehrere GPUs**: Passt das Modell samt Reserve in die kleinste GPU, startet der Agent eine Instanz pro GPU (CUDA und ROCm; `--device CUDA<i>`), jede auf Engine-Port + i, und verteilt Anfragen lokal.
- **Hardware-Neuerkennung** alle 60 Sekunden mit Hysterese; bei geänderter GPU-Zahl oder Backend wird die Engine einmal mit dem neuen Profil neu gestartet. „Keine GPU erkannt“ wird bei laufender GPU-Engine ignoriert.
- Vor jedem (Neu-)Start wird geprüft, ob alle Instanz-Ports frei sind (`external_engine_running`).
- **Überwachung**: Neustart nach Absturz mit Backoff (1, 2, 4, 8 s), höchstens 5 Abstürze in Folge, ein Lauf über 10 Minuten setzt den Zähler zurück. Downloads: Abbruch nach 2 Minuten ohne Daten, bis zu 4 Versuche.
- **Diagnosecodes** im Report: `download_stalled`, `engine_too_old`, `engine_out_of_memory`, `model_load_failed` zusätzlich zu den bisherigen. Die Engine-Ausgabe wird weiterhin nicht gespeichert, nur nach bekannten Fragmenten durchsucht.
- Der Agent meldet Slots, Kontext pro Slot, Backend, gemessene Token-Geschwindigkeit, Engine-Version, RAM, `constrained` (Profil wegen knappem Speicher verkleinert) und Zahl der Instanzen.
- Gemeldete Slots über der Freigabe werden auf die Freigabe gekappt.

## Katalog

- **Gemma-4-Familie** statt nur Gemma 4 26B A4B: `gemma-4-e2b`, `gemma-4-e4b`, `gemma-4-12b`, `gemma-4-26b-a4b` (Standard) in der Klasse `standard`, `gemma-4-31b` in der Klasse `gross`, jeweils aus Googles offiziellen QAT-Q4_0-GGUF-Repositories.
- **Modellklassen** `standard` und `gross`, Mindestanforderungen an RAM/VRAM und empfohlener Kontext pro Slot je Eintrag.
- **`catalog.local.json`**: Der Betreiber ergänzt eigene Einträge; Gateway und Agent laden dieselbe Datei (`--catalog <Pfad>`). Die Datei darf unter Linux/macOS nicht für Gruppe oder andere beschreibbar sein.

## Dashboard

- Start-Einstellungen Slots und Kontext pro Slot (Automatisch, 8k, 32k, 64k, 128k).
- Serverkennzahlen: Backend, GPU, RAM, VRAM, Slots × Kontext, Aktiv/Kapazität, Wartend, Tempo, Engine-Version; Hinweise „Speicher knapp – Profil reduziert“ und „N Instanzen (pro GPU)“.
- Skalierungshinweis je Modell (Auslastung, Warteschlange, bereite Server).
- Katalog nach Klasse mit Warnung, wenn ein Server die Mindestanforderungen nicht erfüllt.
- Aktualisierung alle 10 Sekunden bei geöffnetem Tab.

## Nicht geändert

- Eine Anfrage wird nie automatisch wiederholt; es gibt keinen stillen Modellwechsel.
- Das Audit speichert weiterhin keine Inhalte.
- Statische Engines außerhalb von Agenten sind unverändert nutzbar (Kapazität aus der Konfiguration, Kontext der Zentrale unbekannt, daher kein Kontext-Routing).
