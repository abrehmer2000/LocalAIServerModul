# Umstieg von Ollama auf KI-Basis

Für Teams, die bisher Ollama auf Einzelrechnern nutzen und eine gemeinsame, steuerbare Zentrale wollen. KI-Basis ersetzt Ollama nicht eins zu eins: Es spricht die **OpenAI-** und die **Anthropic-Schnittstelle**, nicht die Ollama-Schnittstelle (`/api/chat`, `/api/generate`).

## Begriffe

| Ollama | KI-Basis | Hinweis |
|---|---|---|
| `ollama serve` | Agent (Dienst auf dem Rechner mit dem Modell) | Der Agent startet `llama-server` und verbindet sich **ausgehend** mit der Zentrale. |
| (kein Gegenstück) | Zentrale | Dashboard, Schlüssel, Audit, Warteschlange; Clients sprechen nur mit ihr. |
| `ollama pull <modell>` | „Server hinzufügen“ → Modell wählen | Download aus dem festen Katalog (Hugging Face) mit Prüfsumme. Eigene Datei: „Eigene GGUF-Datei“, siehe [BETRIEB.md](../BETRIEB.md). |
| Modellname `llama3:8b` | Alias, z. B. `gemma-4-e4b` | Clients nennen den Alias; `GET /v1/models` listet die bereiten. |
| `Modelfile` | Server-Einstellungen (Kontext pro Slot, Slots, GPU/CPU) | Im Dashboard je Server. |
| `OLLAMA_NUM_PARALLEL` | Kapazität (Slots) | Dashboard, Serverkarte, „Kapazität speichern“. |
| kein Zugriffsschutz | API-Schlüssel mit Besitzer | Dashboard → API-Schlüssel; Audit ohne Prompts. |

## Ports und Adressen

| | Ollama | KI-Basis |
|---|---|---|
| API | `http://localhost:11434` | `https://<zentrale>:8443` (TLS, Installations-CA) |
| Oberfläche | keine | Dashboard `http://127.0.0.1:3000`, nur lokal |

Die Dashboard-Adresse ist **nicht** die API-Adresse. Das Panel „Clients verbinden“ trägt die API-Adresse ein.

## `OLLAMA_HOST` und Clients umstellen

Ollama-Clients setzen `OLLAMA_HOST=http://host:11434`. Bei KI-Basis gibt es den Gegenwert pro Schnittstelle:

| Client-Typ | Einstellung |
|---|---|
| OpenAI-kompatible Werkzeuge (Open WebUI, SDKs, IDE-Plugins mit „OpenAI-kompatibel“) | `OPENAI_BASE_URL=https://<zentrale>:8443/v1`, `OPENAI_API_KEY=<Schlüssel>` |
| Claude Code | `ANTHROPIC_BASE_URL=https://<zentrale>:8443`, `ANTHROPIC_AUTH_TOKEN=<Schlüssel>` (Panel „Claude Code verbinden“) |
| Werkzeuge, die nur die Ollama-Schnittstelle sprechen | nicht unterstützt; den OpenAI-Modus des Werkzeugs wählen |

Der Schlüssel ist Pflicht. Das TLS-Zertifikat stammt aus der Installations-CA: CA-Datei im Dashboard unter „Im Netzwerk freigeben“ herunterladen und im Client hinterlegen (`NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`).

## Was anders ist

- **Ein Modell pro Server, mehrere Server pro Alias.** Gleichzeitige Anfragen teilen sich Slots; ist alles belegt, wartet die Anfrage in der Warteschlange oder erhält 429 `model_busy`.
- **Kein automatisches Nachladen.** Modelle laufen, solange der Server läuft; es gibt kein „Modell bei Bedarf laden und entladen“.
- **Kein `ollama run` im Terminal**, kein Modell-Hub zum Teilen eigener Modelle. Der Downloadkatalog ist eine feste Allowlist.
- **Strenge Eingabeprüfung.** Unbekannte Felder führen zu 400; die Fehlermeldung und `param` nennen das Feld ([FEHLERCODES.md](../FEHLERCODES.md)).
- **Audit.** Metadaten je Anfrage (Zeit, Schlüsselbesitzer, Modell, Tokenzahlen, Ergebnis), keine Inhalte.

## Vorgehen

1. Zentrale und einen Agenten einrichten ([README.md](../README.md#erste-schritte-ohne-terminal)).
2. Pro Anwendung oder Team einen Schlüssel erstellen.
3. Clients von `OLLAMA_HOST` auf die OpenAI-Adresse umstellen und Modell-Alias eintragen.
4. Chat-Oberfläche für Endanwender: [Open WebUI](open-webui.md).
