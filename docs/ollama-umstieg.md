# Umstieg von Ollama auf KI-Basis

Für Teams, die bisher Ollama auf Einzelrechnern nutzen und eine gemeinsame, steuerbare Zentrale wollen. KI-Basis ersetzt Ollama nicht eins zu eins: Es spricht die **OpenAI-** und die **Anthropic-Schnittstelle**, dazu eine minimale Ollama-Schnittstelle (`/api/chat`, `/api/generate`, `/api/embed`, `/api/embeddings`, `/api/tags`, `/api/show`, `/api/ps`, `/api/version`; Details im README, Abschnitt „Ollama-kompatible Endpunkte“).

## Begriffe

| Ollama | KI-Basis | Hinweis |
|---|---|---|
| `ollama serve` | Agent (Dienst auf dem Rechner mit dem Modell) | Der Agent startet `llama-server` und verbindet sich **ausgehend** mit der Zentrale. |
| (kein Gegenstück) | Zentrale | Dashboard, Schlüssel, Audit, Warteschlange; Clients sprechen nur mit ihr. |
| `ollama run <modell> [prompt]` | `ki-basis run <modell> [prompt]` | Streamt die Antwort oder startet einen Chat im Terminal (`/bye` beendet, `"""` für mehrzeilige Eingabe, Strg+C bricht nur die Antwort ab). Eingabe aus einer Pipe ist ein einziger Prompt, wie bei Ollama. Siehe README, Abschnitt „Kommandozeile“. |
| `ollama ls` / `ollama ps` / `ollama stop` / `ollama show` | `ki-basis ls` / `ps` / `stop` / `show` | Bereite Modelle, geladene Modelle, Modell entladen (mit Ergebnis, z. B. „bleibt geladen: andere nutzen es gerade“), Modelldaten mit Quelle, Commit und SHA-256. |
| (kein Gegenstück) | `ki-basis login` / `logout` / `env` | Einmal anmelden, danach laufen alle Befehle ohne `sudo` und ohne Umgebungsvariablen. `eval "$(ki-basis env)"` setzt `OPENAI_BASE_URL`, `OPENAI_API_KEY`, `OLLAMA_HOST` und die CA-Pfade für Editor- und Agent-Werkzeuge im selben Terminal (PowerShell: `ki-basis env --shell powershell \| Invoke-Expression`). |
| `ollama rm <modell>` | `ki-basis rm <modellname>` (Administrator) | Entfernt ein Bibliotheksmodell aus dem Katalog, solange kein Server, Plan oder keine Platzfreigabe es nutzt. Katalogmodelle bleiben. |
| `ollama pull <modell>` | „Server hinzufügen“ → Modell wählen | Download aus dem festen Katalog (Hugging Face) mit Prüfsumme. Eigene Datei: „Eigene GGUF-Datei“, siehe [BETRIEB.md](../BETRIEB.md). |
| `ollama pull hf.co/<konto>/<repo>:<quant>` | `ki-basis pull hf.co/<konto>/<repo>:<quant>` (Administrator) oder „Modell von Hugging Face“ (beim Einrichten und bei „Modell hinzufügen“) | Offene Bibliothek: Die Zentrale löst die Referenz über die Hugging-Face-API auf und zeigt Repository, Datei, Größe, Commit, SHA-256 und Lizenz. Bei unbekannter Lizenz fragt der Befehl zusätzlich (`--yes` braucht dann `--lizenz-unbekannt-ok`). Erst nach Ihrer Bestätigung wird das Modell mit festem Commit und Prüfsumme freigegeben. Anschließend stellt `ki-basis pull` es wie `ollama pull` gleich bereit (Download mit SHA-256-Prüfung, Fortschrittsanzeige, bei mehreren Servern `--geraet`); danach reicht `ki-basis run`. `ki-basis pull <katalogmodell>` stellt ein Katalogmodell (z. B. Gemma 4) ebenso in einem Schritt bereit. Modellname: `<repo>-<quant>` in Kleinbuchstaben. Ungeprüft (nicht von KI-Basis getestet), ohne Bilder, keine geteilten GGUF-Dateien. Clients laden nie selbst: `/api/pull` meldet für freigegebene Modelle Erfolg, sonst 403 „Modell erst im Dashboard freigeben“. |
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
| Embeddings (`/api/embed`) | `/api/embed` funktioniert direkt, oder `POST https://<zentrale>:8443/v1/embeddings` mit `model` und `input`; Embedding-GGUF-Datei als Begleitknoten einrichten |
| Textfortsetzung (`/api/generate`) | `POST /v1/completions` mit `model` und `prompt` |
| Werkzeuge, die nur die Ollama-Schnittstelle sprechen | `OLLAMA_HOST=https://<zentrale>:8443` plus Schlüssel als Bearer-Token (`/api/chat`, `generate`, `embed`, `embeddings`, `show`, `ps`, `tags`, `version`); Bilder wie in README „Bilder“; `tools` werden übersetzt; `pull` meldet für bereitgestellte Modelle nur Erfolg, übrige Modellverwaltung (`delete`, `create` u. a.) ergibt 403, das geht über das Dashboard |

Der Schlüssel ist Pflicht. Das TLS-Zertifikat stammt aus der Installations-CA: CA-Datei im Dashboard unter „Im Netzwerk freigeben“ herunterladen und im Client hinterlegen (`NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`).

Dass Claude Code und das OpenAI-Python-SDK gegen KI-Basis laufen, prüft das E2E `validation/e2e/clients.cjs` mit den echten Programmen; ein wöchentlicher CI-Lauf nimmt jeweils die neuesten Versionen.

## Was anders ist

- **Bis zu vier Modelle pro Rechner, mehrere Rechner pro Alias.** Gleichzeitige Anfragen teilen sich Slots; ist alles belegt, wartet die Anfrage in der Warteschlange oder erhält 429 `model_busy`.
- **Laden bei Bedarf ist eine Einstellung pro Modell.** Das Hauptmodell eines Rechners bleibt standardmäßig geladen; weitere Modelle laden mit der ersten Anfrage und werden nach der Leerlaufzeit (Standard 15 min, im Dashboard „Entladen nach“) entladen. Fehlt Speicher, wird das am längsten ungenutzte Bei-Bedarf-Modell verdrängt, feste Modelle nie. `keep_alive` kann die Ladezeit nur verlängern (höchstens 1 h), damit ein Client im Teambetrieb nichts dauerhaft belegt; `/api/ps` zeigt nur wirklich geladene Modelle. Die erste Anfrage wartet, bis das Modell geladen ist (Standard bis 10 min, höchstens `timeout_seconds` der Zentrale minus 30 s; danach antwortet der Agent `model_loading` und die Zentrale weicht einmal auf einen anderen Knoten aus). `timeout_seconds` muss mindestens 60 betragen.
- **Embeddings und Completions** gibt es unter `/v1/embeddings` und `/v1/completions` (sowie `/api/embed`). Ein Server bedient ein Modell; ein Embedding-Modell läuft deshalb als Begleitknoten auf demselben Rechner („Embedding-Modell hinzufügen“ auf der Serverkarte, entfernbar dort oder im Agentenfenster).
- **Kein Modell-Hub** zum Teilen eigener Modelle. Der Downloadkatalog ist eine feste Allowlist; weitere GGUF-Modelle von Hugging Face kommen nur durch Freigabe im Dashboard oder mit `ki-basis pull` hinein (Prüfsumme und Commit gepinnt; entfernbar, sofern ungenutzt). Jeder Agent kann Bibliotheksmodelle in seinen Einstellungen ausschalten, damit eine kompromittierte Zentrale ihm keine beliebigen GGUF-Dateien schicken kann.
- **Eingabeprüfung.** Unbekannte Felder auf der obersten Ebene werden verworfen und nur dem Namen nach im Audit vermerkt; ungültige Werte, `messages`, `tools` und `response_format` ergeben 400, Meldung und `param` nennen das Feld ([FEHLERCODES.md](../FEHLERCODES.md)).
- **Audit.** Metadaten je Anfrage (Zeit, Schlüsselbesitzer, Modell, Tokenzahlen, Ergebnis), keine Inhalte.

## `keep_alive 0` im Teambetrieb

Ein Entladen per `keep_alive: 0` (leere Anfrage oder nach einer normalen Anfrage) würde bei geteilten Modellen allen anderen einen Kaltstart aufzwingen. Deshalb gilt:

- Das Entladen wirkt nur auf Bei-Bedarf-Modelle und nur, wenn kein `keep_alive` mehr läuft, das ein Client gesetzt hat. Sonst bleibt das Modell geladen; die Antwort bleibt Ollama-konform (`done_reason` `unload`). Bei Speichermangel wird weiterhin verdrängt.
- Ein Entladen durch einen Nicht-Administrator wirkt nur, wenn in den letzten 120 s kein anderer Schlüsselbesitzer das Modell genutzt hat; sonst wird es ignoriert (Ergebnis `in_use_by_others`). Wer das Modell allein nutzt, und Administratorschlüssel, entladen sofort.
- Je Schlüssel und Modell wird höchstens ein Entladen alle 30 s angenommen, weitere werden ignoriert. Administratorschlüssel sind nicht begrenzt.
- Jede Entlade-Anfrage steht als Audit-Ereignis `model.unload_requested` (Schlüsselbesitzer, Modell, Knoten, Ergebnis `unloaded`, `ignored_keep_alive` (läuft noch ein `keep_alive`), `not_loaded`, `forwarded` (ältere Agenten melden kein Ergebnis), `rate_limited` oder `in_use_by_others`).
- Hat ein Modell mehrere Knoten, gilt das Entladen nur für den Knoten, der die Anfrage bekommt.
- Weicht die Zentrale auf einen anderen Knoten aus, steht das als `inference.rerouted` im Audit.

## Wann KI-Basis, wann Ollama

| Situation | Besser geeignet |
|---|---|
| Ein Rechner, eine Person, schnell ausprobieren | Ollama |
| Mehrere Anwender oder Anwendungen, eigene Schlüssel je Team | KI-Basis (Schlüssel mit Besitzer, Widerruf wirkt auch auf wartende Anfragen) |
| Faire Verteilung bei Last (ein Vielnutzer blockiert die anderen nicht) | KI-Basis (faire Warteschlange je Schlüssel und Unter-Benutzer) |
| Mehrere Rechner oder GPUs für dasselbe Modell | KI-Basis (weitere Server per „Weiteren Server für dieses Modell hinzufügen“) |
| Nachvollziehbarkeit ohne Inhalte, geprüfte Modelldatei | KI-Basis (Audit mit `model_sha256`, Revision `local-<sha12>` bei eigenen Dateien) |
| Claude Code gegen lokale Modelle | KI-Basis (`/v1/messages`) |
| Mehrere Modelle auf einem Rechner, bei Bedarf geladen | beide (KI-Basis: bis zu vier Modelle je Rechner, feste Modelle werden nie verdrängt) |
| Werkzeuge, die Modellverwaltung der Ollama-Schnittstelle (`pull` u. a.) brauchen | Ollama |
| Eigenen Modell-Hub | Ollama |

## Vorgehen

1. Zentrale und einen Agenten einrichten ([README.md](../README.md#erste-schritte-ohne-terminal)).
2. Pro Anwendung oder Team einen Schlüssel erstellen.
3. Clients von `OLLAMA_HOST` auf die OpenAI-Adresse umstellen und Modell-Alias eintragen.
4. Chat-Oberfläche für Endanwender: [Open WebUI](open-webui.md).

## Werkzeuge ohne Header/CA

Manche Werkzeuge kennen nur `OLLAMA_HOST=http://host:11434` und können weder einen Bearer-Header senden noch eine eigene CA verwenden. Dafür gibt es einen optionalen, standardmäßig ausgeschalteten Zugang (Dashboard, Netzwerk-Bereich, „Ollama-kompatibler Zugang“).

1. Einen eigenen Schlüssel für diese Werkzeuge erstellen (kein Administratorschlüssel).
2. Zugang einschalten, die Client-Netze (z. B. `192.168.1.0/24`; `0.0.0.0/0` und eine leere Liste sind unzulässig) und den Schlüssel eintragen.
3. Firewall: Port 11434 nur für diese Netze öffnen. Läuft auf dem Rechner schon Ollama, ist der Port belegt; Ollama dann beenden.
4. Im Werkzeug `OLLAMA_HOST=http://<zentrale>:11434` setzen.

Sicherheit: Die Verbindung ist unverschlüsselt, und jeder Rechner im erlaubten Netz nutzt den gewählten Schlüssel ohne weitere Anmeldung. Anfragen aus anderen Netzen erhalten 403. Nur `/api/*` ist erreichbar (alles andere 404). Mitgesendete Schlüssel (Authorization, x-api-key) werden auf diesem Port ignoriert, da sie unverschlüsselt übertragen würden. Im Audit steht die Client-IP als Unterbenutzer (`ip:<adresse>`). Ist der Port belegt, zeigt das Dashboard rot „Zugang ist NICHT aktiv“; nach dem Beenden des anderen Programms „Übernehmen“ erneut drücken. Fairness, Kontingent und Audit laufen auf den gewählten Schlüssel; wird er widerrufen, antwortet der Zugang mit 401.

## Rollback bei Schema v6

Beim ersten Start legt die Zentrale `<Datenbank>.pre-v6.bak` an. Zum Zurückgehen die Zentrale beenden, die Sicherung als Datenbank zurückspielen und die alte Programmversion starten. Audit-Einträge, die nach der Migration entstanden sind, gehen dabei verloren.
