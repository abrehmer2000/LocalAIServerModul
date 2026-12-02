# Bauen, prüfen und von Hand starten (Entwickler)

Für Entwickler und Pilot-Tester. Betreiber nutzen [BETRIEB.md](../../BETRIEB.md). Verlaufsdokumente dieses Ordners: [VALIDATION.md](VALIDATION.md), [PRODUCTION-PLAN.md](PRODUCTION-PLAN.md), [IMPLEMENTATION.md](IMPLEMENTATION.md), [PILOT-TEST.md](PILOT-TEST.md), [TEST-MORGEN.md](TEST-MORGEN.md).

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
   Dieser Abschnitt beschreibt eine **statisch konfigurierte** Engine; für Agenten gilt [BETRIEB.md, Anhang „Ohne GUI“](../../BETRIEB.md#anhang-ohne-gui).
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
Herkunft und Prüfsummen sind in [VALIDATION.md](VALIDATION.md) dokumentiert.

Das Skript startet zwei **echte** llama-server-Prozesse mit demselben Modell, ruft das Gateway auf,
prüft Streaming und Audit-Zuordnung zu beiden Knoten und beendet alle Prozesse.
Es benötigt genügend RAM für zwei Modellinstanzen. Es lädt keine Modelle herunter.

## Qualitätsnachweise

Tests prüfen Authentifizierung und Benutzer-ID, fail-closed bei Auditfehlern,
Überlastgrenzen, frühzeitige Übertragung eines SSE-Chunks, Verteilung auf zwei Backends,
unterbrochene Streams, Metadaten ohne Inhalte, parallele Audit-Schreibvorgänge und Manipulationserkennung.
Die HTTP-Testserver simulieren die Engine; ein bestandener Test ersetzt keinen echten Modelltest.

Siehe [IMPLEMENTATION.md](IMPLEMENTATION.md) für Etappen und Grenzen.

