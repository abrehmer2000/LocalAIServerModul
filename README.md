# KI-Basis – lokaler LLM-Zugang

OpenAI- und Anthropic-kompatibles Gateway (inklusive Claude Code) für getrennte Kundeninstallationen.
Go, SQLite und vorhandene Inferenz-Engines; keine Usecase-Bewertung, keine Software-Lizenzprüfung, keine Telemetrie.

## Geführte Einrichtung

Für die Bedienung ohne eingegebene Terminalbefehle siehe
[SETUP-ASSISTENT.md](SETUP-ASSISTENT.md): fünf Schritte in der Zentrale,
lokale Agent-Einrichtung mit Vorprüfung, anbieterneutraler Linux-SSH-Assistent,
verwaltete SSH-Tunnel sowie Sicherung und Agent-Wiederherstellung.
Die Unterstützung und noch vorhandenen Grenzen sind dort einzeln aufgeführt.
Der Umfang wird jetzt eingefroren; Freigabekriterien und die nächsten Schritte stehen im [Produktionsplan](PRODUCTION-PLAN.md).

## Dokumentation

| Dokument | Inhalt |
|---|---|
| [BETRIEB.md](BETRIEB.md) | Betriebshandbuch: von einer CPU zu vielen GPUs, automatische Profile, Überwachung, Ports, Sicherung |
| [UPGRADE.md](UPGRADE.md) | Aktualisierung von Stand 84cc728, `--context-size` pro Slot, Client-Verhalten, Rückweg |
| [CHANGELOG.md](CHANGELOG.md) | Verhaltensänderungen seit 84cc728 |
| [FEHLERCODES.md](FEHLERCODES.md) | Fehler der API und Fehlercodes der Agenten mit Maßnahmen |
| [GLOSSAR.md](GLOSSAR.md) | Einheitliche Begriffe (Zentrale, Agent, Knoten, Instanz, Slot, Freigabe, …) |
| [DASHBOARD-SETUP.md](DASHBOARD-SETUP.md), [SETUP-ASSISTENT.md](SETUP-ASSISTENT.md) | Einrichtung im Browser und per SSH |
| [AGENT-SETUP.md](AGENT-SETUP.md) | Agenten per Kommandozeile |
| [VALIDATION.md](VALIDATION.md), [PRODUCTION-PLAN.md](PRODUCTION-PLAN.md) | Nachweise und Freigabekriterien |

## Aktueller Umfang

- `POST /v1/chat/completions`: Textnachrichten, Tool-Calling, JSON-Antworten und echtes SSE-Streaming.
- `POST /v1/messages`: Anthropic Messages API (Text und Tools, streamend und nicht streamend) für Claude Code. `count_tokens` ist nicht implementiert.
- Faire Warteschlange je Modell mit 429/503-Antworten und `Retry-After`; Batch-Priorität über `X-Priority: background`.
- `GET /v1/models`: konfigurierte Modellnamen.
- Bearer API-Keys, nur als SHA-256-Hash in der Konfiguration.
- Verpflichtende pseudonyme `X-User-ID` für beide API-Endpunkte.
- SQLite-Audit mit angenommenen, abgeschlossenen, fehlgeschlagenen und abgewiesenen Anfragen.
- Hash-Verkettung, Integritätsprüfung beim Start, JSONL-Export und Prüfanker.
- Mehrere statisch konfigurierte Modellserver; kapazitätsgewichtete Auswahl und Überlastgrenzen.
- TLS für entfernte Backends und nichtlokale Gateway-Listener erzwungen.

**Entwicklungsstand:** Der Node-Agent unterstützt jetzt einmaligen Join, mTLS, Heartbeats,
dynamische Anmeldung ohne Gateway-Neustart, Widerruf und automatische Gerätezertifikatserneuerung.
Optional startet er llama-server mit Modell-Prüfsummenprüfung und begrenzten Neustartversuchen.
Siehe `AGENT-SETUP.md` und `examples/config-agents.json`.
Die direkte statische Backend-Konfiguration bleibt für einfache Einzelserver nutzbar.
Das Dashboard unterstützt jetzt Serveranmeldung per Verbindungsdatei, ausgehende Agentenverbindungen,
Modell-Downloads mit Fortschritt und SHA-256-Prüfung, Start/Stopp eigener Modellprozesse,
Audit-Ansicht und einen Streaming-API-Test. Administratorrechte sind von Anwendungs-Keys getrennt.
Die lokale Agenteneinrichtung öffnet sich per Starter im Browser. Siehe [DASHBOARD-SETUP.md](DASHBOARD-SETUP.md).
Agenten wählen Slots, Kontext und GPU-Aufteilung automatisch aus ihrer Hardware (siehe [BETRIEB.md](BETRIEB.md)).
Vollständige Benutzerkontenverwaltung, Embeddings, Bild- und Dokumenteingaben,
signierte Systeminstaller sowie automatische GPU-Treiberinstallation und eine automatische Auswahl vertrauenswürdiger Laufzeit-Downloads fehlen noch. Vom Betreiber ausgewählte Laufzeitarchive können bereits importiert werden.
Eine Kundenauslieferung benötigt weitere Betriebssystem-, Installations- und Sicherheitstests.

## Bauen und prüfen

Go 1.23 oder neuer, empfohlen die aktuelle gepflegte Go-Version. Kein C-Compiler für SQLite notwendig.

```sh
go mod download
go test -race -count=1 ./...
go vet ./...
go build -o bin/ki-basis ./cmd/ki-basis
```

Windows PowerShell:

```powershell
go build -o bin/ki-basis.exe ./cmd/ki-basis
```

## Erster echter Modellaufruf

1. Eine llama.cpp-Version ab Build b8000 (oder Version 1.0.0+; ältere Laufzeiten lehnt der Import mit `runtime_too_old` ab, nicht erkennbare Versionen werden mit Warnung zugelassen) mit `llama-server` und ein dazu passendes GGUF-Modell bereitstellen.
   Dieser Abschnitt beschreibt eine **statisch konfigurierte** Engine; für Agenten gelten [AGENT-SETUP.md](AGENT-SETUP.md) und [DASHBOARD-SETUP.md](DASHBOARD-SETUP.md).
   Modellquelle und Modelllizenz prüfen. Engine-Version und SHA-256 der Gewichte dokumentieren.
2. Engine starten (unter Windows `llama-server.exe`):

```sh
llama-server --model /pfad/modell.gguf --alias gemma-4-26b-a4b --host 127.0.0.1 --port 8081 --ctx-size 4096 --parallel 1
```

3. Schlüssel **einmal lokal** erzeugen:

```sh
./bin/ki-basis keygen
```

Die Ausgabe enthält `key` und `sha256`. Den Schlüssel sicher speichern; nur den Hash in die Konfiguration übernehmen.
Ausgaben nicht in Git, Supportpakete oder gemeinsam genutzte Logs kopieren.

4. `examples/config.json` nach `config.local.json` kopieren, Hash und `revision` ersetzen.
   Die Revision soll Modellprüfsumme, Quantisierung und Engine-Version eindeutig bezeichnen.
5. Gateway starten:

```sh
./bin/ki-basis serve --config config.local.json
```

6. Anfrage senden; `KI_BASIS_API_KEY` vorher über die lokale sichere Umgebung setzen:

```sh
curl --no-buffer http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $KI_BASIS_API_KEY" \
  -H 'X-User-ID: test-user-01' \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemma-4-26b-a4b","messages":[{"role":"user","content":"Antworte kurz auf Deutsch: Was ist eine lokale KI?"}],"stream":true,"max_tokens":64}'
```

7. Audit prüfen und exportieren:

```sh
./bin/ki-basis audit-verify --config config.local.json
./bin/ki-basis audit-export --config config.local.json
```

`sequence` und `head_hash` regelmäßig außerhalb des Gateway-Rechners sichern.
Eine Hash-Kette allein erkennt kein vollständiges Neuschreiben oder Abschneiden ihres Endes durch einen Angreifer mit vollständigem Dateizugriff.

### Offizielles Python-SDK

```python
import os
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8080/v1", api_key=os.environ["KI_BASIS_API_KEY"])
stream = client.chat.completions.create(
    model="gemma-4-26b-a4b",
    messages=[{"role": "user", "content": "Erkläre lokale KI in einem Satz."}],
    max_tokens=64,
    stream=True,
    extra_headers={"X-User-ID": "test-user-01"},
)
for chunk in stream:
    if chunk.choices:
        print(chunk.choices[0].delta.content or "", end="", flush=True)
```

### Automatisierter echter Inferenztest

```sh
python scripts/real_smoke.py --gateway bin/ki-basis --engine /pfad/llama-server --model /pfad/modell.gguf
```

Optional kann derselbe Test mit dem offiziellen OpenAI-Python-SDK ausgeführt werden:

```sh
python -m pip install -r scripts/test-requirements.txt
python scripts/real_smoke.py --gateway bin/ki-basis --engine /pfad/llama-server --model /pfad/modell.gguf --sdk
```

Ein kleines trainiertes Testmodell lässt sich alternativ über einen GitHub-Release beziehen und in GGUF konvertieren:

```sh
python scripts/prepare_test_model.py --output work/tinystories15M.gguf
```

Das ist ausschließlich eine technische Testfixture; sie eignet sich nicht als Kundenmodell.
Herkunft und Prüfsummen sind in `VALIDATION.md` dokumentiert.

Das Skript startet zwei **echte** llama-server-Prozesse mit demselben Modell, ruft das Gateway auf,
prüft Streaming und Audit-Zuordnung zu beiden Knoten und beendet alle Prozesse.
Es benötigt genügend RAM für zwei Modellinstanzen. Es lädt keine Modelle herunter.

## Claude Code anbinden

Das Gateway spricht neben der OpenAI-API (`/v1/chat/completions`, inkl. Tool-Calling) auch die Anthropic Messages API (`/v1/messages`). Claude Code verwendet sie ohne Zusatzsoftware.

### 1. Gateway vorbereiten

Ein Listener außerhalb von Loopback verlangt TLS. Für ein Netz mit privater CA:

```sh
./bin/ki-basis init-tls --dir pki --host gateway.firma.intern
```

`--host` muss der Name sein, den Claude Code verwendet. In der Konfiguration `listen` (z. B. `0.0.0.0:8443`) sowie `tls_cert` und `tls_key` setzen. `pki/ca.crt` ist die öffentliche CA-Datei, die auf die Rechner der Entwickler kopiert wird.

Empfohlene Werte. Das sind inzwischen auch die Standardwerte und die Werte in `examples/config*.json`. Ältere Konfigurationen, die die früheren Werte (180 / 1048576 / 2048) ausdrücklich setzen, überschreiben sie und müssen angepasst werden (siehe [UPGRADE.md](UPGRADE.md)):

```json
{
  "timeout_seconds": 900,
  "max_body_bytes": 8388608,
  "max_output_tokens": 32768
}
```

Claude Code sendet große Prompts mit vielen Werkzeugdefinitionen, daher braucht jeder Slot mindestens **32768 Token Kontext**: `--context-size 32768` beim Agent (gilt pro Slot) beziehungsweise „32k“ im Dashboard. Die Warteschlange (`queue_max`, `queue_max_per_key`, `queue_wait_seconds`) ist im Abschnitt „Last und Warteschlange“ beschrieben.

### 2. Umgebung des Entwicklers

```sh
export ANTHROPIC_BASE_URL=https://gateway.firma.intern:8443
export ANTHROPIC_AUTH_TOKEN=kb_...                 # der Key aus keygen
export ANTHROPIC_CUSTOM_HEADERS="X-User-ID: vorname.nachname"
export NODE_EXTRA_CA_CERTS=/pfad/zu/ca.crt         # private CA des Gateways
export ANTHROPIC_MODEL=gemma-4-26b-a4b             # Alias aus GET /v1/models
export ANTHROPIC_SMALL_FAST_MODEL=gemma-4-26b-a4b  # kleines Modell ebenfalls auf den Alias
claude
```

- `ANTHROPIC_BASE_URL` ohne Pfad: Claude Code ergänzt `/v1/messages` selbst.
- `ANTHROPIC_AUTH_TOKEN` sendet `Authorization: Bearer`. `ANTHROPIC_API_KEY` verwendet den Header `x-api-key`, den das Gateway nicht auswertet (401).
- `ANTHROPIC_CUSTOM_HEADERS` liefert die Pflicht-Benutzer-ID. Sie muss dem Format unter „API-Vertrag“ entsprechen.
- `NODE_EXTRA_CA_CERTS` ist nur nötig, wenn das Zertifikat von einer privaten CA stammt.
- Alle Modellvariablen (`ANTHROPIC_MODEL`, `ANTHROPIC_SMALL_FAST_MODEL`, bei neueren Claude-Code-Versionen auch `ANTHROPIC_DEFAULT_*_MODEL`) müssen auf einen Alias zeigen, den `GET /v1/models` liefert. Andere Namen führen zu 404 `model_not_found`. Die Variablen gehören zu Claude Code; sie sind nicht Teil dieses Repositorys, und ihre Namen können sich mit der Claude-Code-Version ändern.

### 3. Verhalten und Grenzen

- Der **erste Aufruf kann auf CPU mehrere Minuten dauern**, weil der große System-Prompt zuerst verarbeitet werden muss. Spätere Anfragen derselben Unterhaltung profitieren vom Prompt-Cache, wenn sie auf demselben Knoten landen (Affinität). `timeout_seconds` entsprechend hoch halten.
- Bei Auslastung wartet die Anfrage; 429 und 503 sind wiederholbar, 400 `context_too_large` nicht (der Client muss den Kontext verdichten). Details: [FEHLERCODES.md](FEHLERCODES.md).
- `/v1/messages/count_tokens` ist nicht implementiert (404). `metadata`, `thinking`, `context_management`, `service_tier` und `top_k` werden akzeptiert und verworfen. Bild- und Dokumentblöcke werden abgelehnt (auch verschachtelt).
- Qualität und Werkzeugnutzung hängen vom Modell ab. Tool-Aufrufe werden unverändert an die Engine weitergegeben.

### 4. Batch-Werkzeuge mit niedriger Priorität

Automatisierte Läufe (z. B. Prozesslog, nächtliche Auswertung) sollen interaktive Nutzer nicht verdrängen. Dafür den Header `X-Priority: background` senden; solche Anfragen nutzen nur Kapazität, auf die niemand interaktiv wartet.

```sh
curl https://gateway.firma.intern:8443/v1/messages \
  --cacert pki/ca.crt \
  -H "Authorization: Bearer $KI_BASIS_API_KEY" \
  -H 'X-User-ID: batch-nachtlauf' \
  -H 'X-Priority: background' \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemma-4-26b-a4b","max_tokens":256,"messages":[{"role":"user","content":"Fasse den Log zusammen."}]}'
```

## Zweiten Server anbinden

Für den ersten lokalen Nachweis eine zweite Engine mit demselben Modell und Alias auf einem eigenen Port starten, z. B. 8181.
Ports direkt oberhalb von 8081 sind ungeeignet, wenn auf demselben Rechner ein Agent läuft: Agenten starten Instanz *i* auf Engine-Port + *i* (Agentenfenster: ab 8082, CLI: ab 8081); ein belegter Port führt dort zu `external_engine_running`.
Einen zweiten Eintrag in `nodes` ergänzen:

```json
{
  "id": "local-02",
  "url": "http://127.0.0.1:8181",
  "model": "gemma-4-26b-a4b",
  "upstream_model": "gemma-4-26b-a4b",
  "revision": "GLEICHE_REVISION_WIE_LOCAL_01",
  "capacity": 1
}
```

Für einen anderen Rechner muss `url` eine HTTPS-Adresse sein. `ca_file` kann die vertrauenswürdige private CA enthalten.
`key_env` kann den Namen einer Umgebungsvariable mit dem Engine-API-Key enthalten.
Gateway-API-Key und Benutzer-ID werden niemals an die Engine weitergereicht.
Eine Engine nur im privaten Netz bereitstellen und auf Gateway-Zugriff begrenzen; der Prototyp hat noch für statische Backends keine automatische mTLS-Geräteregistrierung. Für Agenten `AGENT-SETUP.md` verwenden.

## Last und Warteschlange

Anfragen, für die gerade kein Slot frei ist, warten im Gateway statt sofort abgewiesen zu werden.

- `queue_max` (Standard 256): maximale Zahl wartender Anfragen.
- `queue_max_per_key` (Standard `max(4, queue_max/2)`, also 128 bei `queue_max` 256; höchstens `queue_max`): maximale Zahl wartender Anfragen je API-Key und Modell; weitere Anfragen dieses Keys erhalten 429, andere Keys sind nicht betroffen. Die Warteschlange ist fair in zwei Stufen: reihum über API-Keys, dann über Benutzer (`X-User-ID`) eines Keys.
- Fällt das letzte bereite Replikat eines Modells aus (Lease abgelaufen, nicht bereit, widerrufen), erhalten wartende Anfragen sofort 503. Ein statischer Knoten mit 3 Fehlern in Folge gilt 30 s als `unavailable`, danach darf eine Testanfrage (`half-open`) ihn wieder verwenden.
- `queue_wait_seconds` (Standard `min(120, timeout_seconds)`): maximale Wartezeit je Anfrage.
- Batch-Werkzeuge (z. B. der Prozesslog) senden den Header `X-Priority: background`; interaktive Anfragen werden bevorzugt.
- 429 mit `Retry-After`: Warteschlange voll oder Wartezeit überschritten. Der Client soll später erneut versuchen.
- 503 `model_unavailable`: kein bereiter Server für das Modell vorhanden; die Antwort kommt sofort, ohne Warten.
- Fairness: Die Reihenfolge wird je Schlüssel und Benutzer ausgeglichen, ein einzelner Client kann die Warteschlange nicht monopolisieren.
- Die Kapazität folgt den von den Agents gemeldeten Slots, begrenzt auf die in der Freigabe (Admin-Grant) festgelegte Obergrenze.

## API-Vertrag

Unterstützte Felder: `model`, `messages` (Text; Rollen system/developer/user/assistant; optional name),
`stream`, `max_tokens` oder `max_completion_tokens`, `temperature`, `top_p`, `stop`, `seed`,
`frequency_penalty`, `presence_penalty`, `stream_options.include_usage`, `n` (nur 1), optional `user`.
Ein gesetztes `user` muss `X-User-ID` entsprechen und wird vor der Weiterleitung entfernt.
Zusätzlich: `tools`, `tool_choice`, `parallel_tool_calls` (Tool-Calling; Rollen `tool` und `tool_calls` in Nachrichten) und `chat_template_kwargs.enable_thinking`.
Unbekannte Felder werden abgewiesen. Bilder, Embeddings und weitere Endpunkte werden nicht unterstützt.
Die tatsächliche Parameterunterstützung hängt außerdem von der verwendeten Engine ab.

- `X-User-ID`: 1–128 ASCII-Zeichen, Buchstaben/Ziffern sowie `._:-`; Beginn mit Buchstabe/Ziffer.
- Die Kundenanwendung muss die ID aus ihrer Anmeldung ableiten. Sie ist keine vom Gateway geprüfte Personenidentität.
- Jede Anfrage erhält `X-Request-ID` zur Audit-Zuordnung.
- Fehlende/falsche Keys: 401. Fehlende Benutzer-ID/ungültige Anfrage: 400. Unbekanntes Modell: 404.
- Siehe Abschnitt "Last und Warteschlange" für 429 und 503 `model_unavailable`/`shutting_down`; 400 `context_too_large` bei zu langem Prompt; 499 `client_cancelled` nur im Audit. Alle Codes: [FEHLERCODES.md](FEHLERCODES.md).
- Engine-Fehler: 502; Zeitüberschreitung vor Streambeginn: 504.
- Bei Streamfehlern nach Antwortbeginn: Fehlerereignis ohne `[DONE]`. Keine automatische Wiederholung.
- Kein stiller Modellwechsel. Ein öffentlicher Modellalias muss auf allen Replikaten dieselbe deklarierte Revision haben.
- Ausgabe- und Körpergrößen sowie Laufzeiten sind begrenzt. Die tatsächliche Kontextgrenze muss zusätzlich in der Engine konfiguriert werden.
- Keine per-Key-Kontingente oder fein abgestuften Berechtigungen im ersten Stand.

## Audit und Betrieb

Audit enthält ausschließlich die Felder des strukturierten Event-Schemas: Zeit, Sequenz, Anfrage-ID,
Key-ID, Benutzer-ID, Modell, deklarierte Revision, Knoten, Status, Ergebnis, Laufzeit und Tokenzahlen, soweit geliefert.
Weder Inhalte noch Inhaltsprüfsummen oder rohe Engine-Fehlermeldungen werden gespeichert.
Abgewiesene unbekannte Keys werden ohne vom Aufrufer behauptete Identität erfasst.

Vor Inferenzbeginn muss der Annahmeeintrag dauerhaft gespeichert sein.
Schlägt eine Audit-Schreiboperation fehl, nimmt der Prozess bis zur Fehlerbehebung und einem Neustart keine neuen API-Anfragen an.
Eine bereits ausgegebene Antwort lässt sich bei nachträglichem Speicherausfall nicht zurücknehmen;
der vorherige Annahmeeintrag bleibt als unvollständiger Vorgang nachvollziehbar.

Der Gateway-Start wird erfasst. Agent-Registrierung, Token-Ausgabe und Widerruf werden zusätzlich mit Geräteidentität beziehungsweise lokalem OS-Benutzernamen protokolliert. Konfigurationsänderungen über eine Datei sind weiterhin keine personengebundenen Verwaltungsaktionen.
Manuelle Dateiänderungen müssen betrieblich kontrolliert werden; Dashboard-Aktionen werden mit Administrator-Benutzer-ID protokolliert.

SQLite im lokalen Datenverzeichnis betreiben, nicht auf einer Netzwerkfreigabe. Dienste ohne erhöhte Rechte ausführen.
Unter Windows die ACL des Datenverzeichnisses auf das Dienstkonto und berechtigte Administratoren beschränken.
Für den jetzigen Stand: Gateway für Backups beenden und das komplette Datenverzeichnis konsistent sichern.
Automatische Aufbewahrungsfristen, Backupbefehl und sichere Schema-Upgrades folgen vor dem Kundenpilot.

`/healthz` zeigt die Erreichbarkeit des HTTP-Prozesses, keine Garantie für Modell- oder Audit-Verfügbarkeit.

## Qualitätsnachweise

Tests prüfen Authentifizierung und Benutzer-ID, fail-closed bei Auditfehlern,
Überlastgrenzen, frühzeitige Übertragung eines SSE-Chunks, Verteilung auf zwei Backends,
unterbrochene Streams, Metadaten ohne Inhalte, parallele Audit-Schreibvorgänge und Manipulationserkennung.
Die HTTP-Testserver simulieren die Engine; ein bestandener Test ersetzt keinen echten Modelltest.

Siehe `IMPLEMENTATION.md` für Etappen und Grenzen.

## Standardmodell und Statusoberfläche

Gewünschter Standard ist Gemma 4 26B A4B (MoE), offizielles GGUF-Profil `google/gemma-4-26B-A4B-it-qat-q4_0-gguf`. Der Katalog enthält die ganze Gemma-4-Familie (siehe „Weitere Modelle“).
Der Alias `gemma-4-26b-a4b` ist in Beispielen und Join-Defaults hinterlegt.
Das hinterlegte Profil bedeutet keine erfolgte Installation und ersetzt keinen Hardwaretest.

Die Statusoberfläche ist im Gateway unter `/` eingebettet, ohne separate Frontend-Abhängigkeiten.
`GET /v1/status` benötigt Key und Benutzer-ID und wird im Audit erfasst. Es liefert Knotenstatus ohne Adressen oder Geheimnisse.
Statische Backends werden als konfiguriert angezeigt; als bereit zählen nur Agenten mit gültiger Bereitschaftsmeldung.
Der Key bleibt in der Oberfläche ausschließlich im Arbeitsspeicher des Tabs.

Lokales Webpreview: `python3 scripts/dev_preview.py` (Port 3000).
Vier-Plattform-Pilot und Gemma-Startparameter: `PILOT-TEST.md`.

## Mac mit Apple Silicon: Vorschau ohne Entwicklungswerkzeuge

Das Paket aus dem GitHub-Workflow „Mac Apple Silicon Preview“ vollständig entpacken und `Start.command` öffnen.
Es enthält eine native macOS-arm64-Datei. Die lokale Vorschau benötigt weder Go/Python noch Modellgewichte.
API-Key und Benutzer-ID erscheinen im lokalen Terminal. Daten und Schlüssel bleiben im Verzeichnis `Daten`.
Manueller Start: `./ki-basis quickstart --dir ./Daten --open-browser`.
Der Entwicklungsbuild ist unsigniert und kann eine macOS-Freigabe erfordern.
## Weitere Modelle (Modellklassen)

Der Downloadkatalog ist eine feste Allowlist. Eingebaut ist die Gemma-4-Familie aus Googles offiziellen QAT-Q4_0-GGUF-Repositories: `gemma-4-e2b`, `gemma-4-e4b`, `gemma-4-12b`, `gemma-4-26b-a4b` (Klasse `standard`) und `gemma-4-31b` (Klasse `gross`, braucht eine GPU). Weitere Modelle trägt der Betreiber in eine lokale Datei `catalog.local.json` ein – ein JSON-Array. Pro Eintrag sind Name, Alias, Klasse (`standard` oder `gross`), Repository, Dateiname und Lizenz Pflicht (unbekannte Felder werden abgelehnt); `min_ram_bytes`, `min_vram_bytes` (0 = keine Vorgabe) und `recommended_ctx_per_slot` sind optional. Das Beispiel enthält bewusst nur Platzhalterwerte:

```json
[
  {
    "name": "Beispielmodell 70B",
    "alias": "beispiel-modell-70b",
    "class": "gross",
    "repository": "beispiel-org/beispiel-modell-GGUF",
    "filename": "beispiel-modell-q4.gguf",
    "quantization": "Q4 · GGUF",
    "source": "https://huggingface.co/beispiel-org/beispiel-modell-GGUF",
    "license": "Beispiel-Lizenz",
    "min_ram_bytes": 68719476736,
    "min_vram_bytes": 0,
    "recommended_ctx_per_slot": 32768
  }
]
```

- Der Betreiber prüft Lizenz und Quelle selbst, bevor er einen Eintrag aufnimmt. KI-Basis verifiziert sie nicht; heruntergeladen wird nur, was auf einen festen Commit und SHA-256 aufgelöst werden kann.
- Gateway (`serve`), Agent und `quickstart` laden dieselbe Datei (`--catalog <Pfad>`; Standard: `catalog.local.json` neben der Konfiguration, neben dem Agent-Zustand bzw. im `--dir` von `quickstart`; eine fehlende Datei ist in Ordnung, eine ungültige bricht mit klarer Meldung ab). Dateiprüfungen unter Linux und macOS: Die Datei ist kein Symlink (diese Prüfung gilt auch unter Windows), ein normales File, nicht für Gruppe/andere beschreibbar (`chmod go-w`) und gehört dem aktuellen Benutzer oder root; das übergeordnete Verzeichnis darf ebenfalls nicht für Gruppe/andere beschreibbar sein und muss dem Benutzer oder root gehören. Unter Windows entfallen die Modus- und Besitzerprüfungen.
- Optionales Pinning: Ein Eintrag (auch lokal) kann `commit` (40 Hex-Zeichen, klein) und `sha256` (64 Hex-Zeichen, klein) tragen. Dann löst das Gateway exakt diesen Commit auf (HF-API-Revision), bricht bei abweichendem Commit/Hash ab, und der Agent lehnt jeden Plan mit anderem Commit oder Hash ab – ein kompromittiertes Gateway kann so keinen älteren Commit oder eine andere Datei im freigegebenen Repository erzwingen. Die eingebauten Einträge sind nicht gepinnt; Betreiber pinnen eigene Einträge, hier mit klar erfundenen Werten:

```json
[
  {
    "name": "Beispielmodell 70B",
    "alias": "beispiel-modell-70b",
    "class": "gross",
    "repository": "beispiel-org/beispiel-modell-GGUF",
    "filename": "beispiel-modell-q4.gguf",
    "license": "Beispiel-Lizenz",
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
]
```

- `recommended_ctx_per_slot`: 0/weggelassen = keine Empfehlung, sonst 512 bis 131072 (Engine-Grenze). Die Allowlist des Agenten bleibt lokal und ist damit eine Sicherheitseigenschaft: Das Gateway kann dem Agenten kein Modell aufzwingen, das dort nicht freigegeben wurde.
- Ungültige Einträge (Repository ohne `owner/name`, Dateiname mit Pfadtrennern oder ohne `.gguf`, doppelter Alias, unbekannte Klasse, fehlende Lizenz) lassen den Start mit Fehler abbrechen.
- Das Dashboard zeigt den Katalog nach Klasse (Standard / Groß) mit Mindestanforderungen und warnt, wenn ein Server weniger RAM/VRAM meldet.
