# KI-Basis – lokaler LLM-Zugang

KI-Basis stellt Sprachmodelle auf eigenen Rechnern bereit und spricht dabei die OpenAI-API (`/v1/chat/completions`) und die Anthropic-Messages-API (`/v1/messages`, damit auch Claude Code). Es gibt keine Telemetrie und keine Cloud-Abhängigkeit; das Audit enthält nur Metadaten, nie Inhalte.

Die Bausteine: Die **Zentrale** nimmt Anfragen an, prüft API-Schlüssel, führt das Audit und verteilt auf **Knoten**. Ein **Agent** auf jedem Modellserver lädt das Modell und die Inferenz-Laufzeit (llama.cpp) selbst herunter und startet sie. Begriffe: [GLOSSAR.md](GLOSSAR.md).

## Installation ohne Terminal

Der einfachste Weg: **Code → Download ZIP**, entpacken, im Ordner
[`installer`](installer/README.md) die Startdatei für das eigene System
doppelklicken. Der Installer baut KI-Basis aus diesem Quellcode, lädt die
KI-Laufzeit und richtet Zentrale und KI-Server ein, ohne Administratorrechte.
Ebenso lässt sich der Rechner mit einer bestehenden Zentrale verbinden.
Aktualisieren und Deinstallieren gehen auf demselben Weg. Die Anleitung mit
Bildern steht in [installer/README.md](installer/README.md).

Der Installer richtet KI-Basis für den angemeldeten Benutzer ein (Start bei der
Anmeldung, keine Administratorrechte). Für Server und den Betrieb im Unternehmen
(Dienst, der schon vor einer Anmeldung läuft, Firewall-Regel, mehrere Anwender)
nehmen Sie die Pakete unter „Erste Schritte“ (MSI, pkg, deb, rpm); Server ohne
Desktop und Automatisierung bleiben bei Befehlszeile und SSH-Assistent.

## Erste Schritte (ohne Terminal)

1. **Installer holen und ausführen.** Aus dem Release das Paket für Ihr Betriebssystem öffnen:
   - Windows: `KI-Basis-<Version>-windows-amd64.msi`. Es installiert die Zentrale als Dienst und legt Startmenü-Einträge „KI-Basis öffnen“ und „KI-Basis Server hinzufügen“ an.
   - macOS: `KI-Basis-<Version>-macos.pkg` (Apple Silicon und Intel). Die Zentrale startet nach der Installation als Dienst.
   - Linux: `.deb` oder `.rpm` mit dem Software-Center oder Paketmanager (Details in [BETRIEB.md](BETRIEB.md#dienste-und-installer)). Die Dienste werden installiert, aber nicht gestartet.
   Dateinamen mit `-unsigned` sind nicht signiert; Windows und macOS warnen dann vor dem Installieren. Das ist erwartetes Verhalten, bis der Hersteller die Pakete signiert.
2. **Dashboard öffnen.** „KI-Basis öffnen“ im Startmenü beziehungsweise Anwendungsmenü wählen. Der Browser zeigt das Dashboard unter `http://127.0.0.1:3000`. Meldet es sich mit einer Anmeldeseite, den Administrator-Schlüssel aus der Datei `access.json` im Datenverzeichnis der Zentrale einfügen (Pfade in [BETRIEB.md](BETRIEB.md#dienste-und-installer)); das Feld „Benutzer-ID“ ist optional.
3. **Ersten Server hinzufügen.** Im Dashboard „Server hinzufügen“ wählen, einen Namen vergeben und die Verbindungsdatei herunterladen. Dann auf dem Modellserver das Agentenfenster öffnen („KI-Basis Server hinzufügen“, oder `http://127.0.0.1:3100` bei laufendem Agent-Dienst) und die Datei importieren. **Läuft das Modell auf demselben Rechner wie die Zentrale**, wählen Sie stattdessen „Diesen Rechner verwenden“: kein Download, keine Datei, kein zweites Fenster; die Zentrale meldet den lokalen Agenten an und startet ihn bei Bedarf.
4. **Modell wählen.** Im Dashboard den Server und ein Modell aus dem Katalog wählen („Herunterladen und starten“). Der Agent lädt bei Bedarf automatisch die passende llama.cpp-Laufzeit herunter (siehe [BETRIEB.md](BETRIEB.md#laufzeiten-llamacpp)) und das Modell von Hugging Face; Fortschritt und Fehler zeigt das Dashboard. Weitere GGUF-Modelle: „Modell von Hugging Face“ im Dashboard, Referenz `hf.co/<konto>/<repo>:<quant>`. Die Zentrale zeigt Datei, Größe, Commit, SHA-256 und Lizenz (ungeprüft, ohne Bilder); erst nach Ihrer Bestätigung wird das Modell mit Prüfsumme heruntergeladen. Ohne `:<quant>` wählt die Zentrale wie Ollama `Q4_K_M`, sofern vorhanden; die Quantisierung im Namen kommt immer aus der Datei. Ein Modell mit unbekannter Lizenz braucht eine eigene Bestätigung. Entfernen: „Aus Bibliothek entfernen“ (nur ohne Server, Plan oder offenen Slot-Auftrag, sonst `hub_model_in_use`). Wer der Zentrale nicht blind vertraut, schaltet im lokalen Agentenfenster unter „Erweiterte Einstellungen“ „Modelle aus der offenen Bibliothek erlauben“ aus (Standard: an); der Server lehnt dann Bibliotheksmodelle mit `hub_models_disabled` ab und das Dashboard bietet sie ihm nicht an. Für Claude Code braucht jeder Slot mindestens 32k Kontext.
5. **Schlüssel für die Anwender anlegen.** Unter „API-Schlüssel“ einen Schlüssel pro Anwendung oder Team erstellen. Der Besitzer des Schlüssels ist die Identität im Audit; ein Header `X-User-ID` ist nicht nötig.
6. **Clients verbinden.** Das Panel „Claude Code verbinden“ erzeugt die Einstellungen zum Kopieren (siehe unten). Für Chat im Browser: `docs/open-webui.md` (im Repository, nicht im Paket).

Hinweis zum ersten Login: Auf Linux und macOS kann nur ein Administrator die Datei `access.json` lesen (Dateirechte 0600, Besitzer ist der Dienstbenutzer). „KI-Basis öffnen“ fragt deshalb einmalig per Administrator-Dialog (Linux: `pkexec`/polkit, macOS: Systemdialog) nach der Berechtigung und öffnet das Dashboard über einen einmaligen lokalen Anmeldelink; ohne Administratorrechte, ohne `pkexec` oder bei Abbruch bleibt die Anmeldeseite, und der Schlüssel kommt von Hand aus `access.json` (`sudo cat <Datenverzeichnis>/access.json`). Auf Windows trägt „KI-Basis öffnen“ den Schlüssel automatisch ein, wenn Ihr Benutzer die Datei lesen darf, sonst erscheint die Anmeldeseite.

## Im Netzwerk erreichbar machen

Standardmäßig lauscht die Zentrale nur lokal. Für andere Rechner und Anwender: Dashboard, Bereich **Im Netzwerk freigeben**, den Namen oder die IP angeben, unter der Clients die Zentrale erreichen, und übernehmen. Danach den Port in der Firewall des Rechners öffnen und das CA-Zertifikat (Schaltfläche „CA-Zertifikat herunterladen“) den Clients mitgeben. Tragen Sie es möglichst nur in den Anwendungen ein, die die Zentrale nutzen (z. B. `NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`, siehe `ki-basis env`), nicht im Zertifikatsspeicher des Betriebssystems: Wer den privaten CA-Schlüssel der Zentrale hat, könnte sonst Zertifikate für beliebige Websites ausstellen ([BETRIEB.md](BETRIEB.md#sicherheitsgrenzen-im-betrieb)). Die Verbindung ist immer TLS-gesichert; das Dashboard bleibt nur lokal erreichbar. Einzelheiten: [BETRIEB.md](BETRIEB.md#netzwerk-freigeben).

## Claude Code verbinden

Im Dashboard das Panel **Claude Code verbinden** öffnen: Adresse der Zentrale, Schlüssel (vorhandenen einfügen oder neuen erstellen), Modell und Betriebssystem wählen, die CA-Datei angeben und die Vorlagen kopieren. Sie enthalten `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN`, die Modellvariablen und `NODE_EXTRA_CA_CERTS`, sowohl als `~/.claude/settings.json` als auch als Shell-Befehle (bash/zsh, PowerShell).

Wichtig:

- `ANTHROPIC_AUTH_TOKEN` (Bearer) und `ANTHROPIC_API_KEY` (Header `x-api-key`, Standard der Anthropic-SDKs) funktionieren auf `/v1/messages`; auf allen anderen Pfaden gilt nur `Authorization: Bearer`.
- Alle Modellvariablen müssen auf einen Alias zeigen, den `GET /v1/models` liefert; andere Namen führen zu 404 `model_not_found`.
- `NODE_EXTRA_CA_CERTS` ist nötig, solange das Zertifikat aus der Installations-CA stammt (Normalfall).
- Der erste Aufruf kann auf CPU mehrere Minuten dauern (großer System-Prompt). `timeout_seconds` (Standard 900) muss dafür reichen.
- `/v1/messages/count_tokens` liefert eine Schätzung nach Zeichenzahl (kein Tokenizer), kein 404. Unbekannte Felder auf `/v1/messages` werden verworfen und nur dem Namen nach im Audit vermerkt. Bildblöcke (Base64) gehen nur an Modelle mit Bildunterstützung (siehe „Bilder“), Dokumentblöcke werden abgelehnt. Qualität und Werkzeugnutzung hängen vom Modell ab.
- Automatische Läufe (Batch) senden `X-Priority: background`; sie nutzen nur Kapazität, auf die niemand interaktiv wartet.

## API in Kürze

- `POST /v1/chat/completions`: Text, Tool-Calling, JSON-Antworten, SSE-Streaming. Unterstützt sind `model`, `messages`, `stream`, `max_tokens`/`max_completion_tokens`, `temperature`, `top_p`, `stop`, `seed`, `frequency_penalty`, `presence_penalty`, `stream_options.include_usage`, `n` (nur 1), `user`, `tools`, `tool_choice`, `parallel_tool_calls`, `chat_template_kwargs.enable_thinking`, `top_k`, `min_p`, `repeat_penalty`, `logit_bias`, `response_format` (`text`, `json_object`, `json_schema`), `continue_final_message`, `add_generation_prompt`. Üblicherweise mitgesendete OpenAI-Felder (`reasoning_effort`, `metadata`, `store`, `service_tier`, `prompt_cache_key`, `safety_identifier`, `verbosity`) werden angenommen und verworfen, ebenso alle anderen unbekannten Felder der obersten Ebene (z. B. `logprobs`, `functions`, `prediction`, `modalities`); das Audit-Feld `ignored_fields` nennt nur die Namen. Streng geprüft bleiben `messages`, `tools`, `response_format` und die Werte bekannter Felder: ungültig ergibt 400, Meldung und `param` nennen das Feld.
- `POST /v1/completions` (Text-Completion, OpenAI-Format) und `POST /v1/embeddings` (Vektoren aus einer Embedding-Datei; `input` als Text oder Liste, `encoding_format` nur `float`). Embeddings brauchen ein eigenes Modell („Eigene Embedding-GGUF-Datei“, Alias `local-embedding-gguf`), das der Betreiber freigibt.
- `POST /v1/messages`: Anthropic Messages API (Text und Tools, streamend und nicht streamend; Schlüssel als Bearer oder `x-api-key`).
- `GET /v1/models`, `GET /v1/status` (Knotenstatus ohne Adressen), `GET /healthz`.
- `GET /v1/models/{modell}/capabilities`: Was das Modell kann, ohne die Engine zu fragen: `capabilities` mit `vision`, `state`, `revision`, `context_per_slot`, `slots_total`, `slots_free`, `slots_active`, `queue_length`, dazu `import_leases`, `max_output_tokens`, `generation_timeout_seconds`, `queue_wait_seconds`. `vision` bleibt während eines Neustarts wahr; Bildanfragen erhalten dann 503 und können wiederholt werden.
- `POST /v1/import-leases`, `PUT` und `DELETE /v1/import-leases/{id}`: Eine Anwendung meldet einen laufenden Import an (`{"ttl_seconds": 1–300}`, Standard 120), erneuert und beendet ihn. Solange eine Reservierung besteht, hält die Zentrale kein laufendes Modell an ([BETRIEB.md](BETRIEB.md#laufende-importe)).
- Authentifizierung: `Authorization: Bearer <Schlüssel>`. Die Identität (Besitzer) ergibt sich aus dem Schlüssel.
- `X-User-ID` ist **optional**: Wer mehrere Endnutzer hinter einem Schlüssel bedient, kann damit einen Unter-Benutzer benennen (1–128 Zeichen: Buchstaben, Ziffern, `._:-`). Im Audit steht dann `user_id` = Besitzer des Schlüssels und `sub_user` = der Header; die Warteschlange verteilt fair nach Unter-Benutzer. Ein gesetztes Feld `user` im Body muss dem Header entsprechen.
- Jede Antwort enthält `X-Request-ID` zur Zuordnung im Audit. Fehlercodes: [FEHLERCODES.md](FEHLERCODES.md). Faire Warteschlange: 429 `model_busy` mit `Retry-After`, 503 `model_unavailable` ohne bereiten Server.
- Weder Prompts noch Antworten werden gespeichert. Es gibt keine Kontingente je Schlüssel und keine Bilderzeugung. Fehler sind deutsch, nennen das fehlerhafte Feld in `param` und tragen einen stabilen `code` ([FEHLERCODES.md](FEHLERCODES.md)); der Header `X-Error-Code` nennt dazu den gemeinsamen Namen.

## Bilder

Gemma 4 versteht Bilder, wenn die Engine eine Projektor-Datei kennt. Die Datei heißt `<Modelldatei ohne .gguf>.mmproj.gguf` und liegt neben der Modelldatei. Katalogmodelle liegen als `<sha>.gguf` im Ordner `models` im Datenordner des Agenten (unter Windows `C:\ProgramData\KI-Basis\Agent\models`, siehe [BETRIEB.md](BETRIEB.md)); der Projektor heißt dort `<sha>.mmproj.gguf`. Neben eigenen Modelldateien liegende `*mmproj*.gguf`-Dateien werden nicht mehr geladen: Der Agent kopiert nur die freigegebene Modelldatei in seinen privaten Modellordner, eigene Modelle laufen daher ohne Bilder. Der Agent startet die Engine dann mit `--mmproj`, rechnet die Dateigröße als zusätzlichen Speicherbedarf ein und meldet die Fähigkeit „vision“; Bildanfragen gehen nur an Knoten mit dieser Fähigkeit. Hat ein Katalogeintrag einen festen Projektor (`mmproj` mit Dateiname, SHA-256 und Größe), lädt der Agent ihn nach dem Modell im selben Auftrag, prüft die SHA-256 und legt ihn als `<sha>.mmproj.gguf` ab. Scheitert nur der Projektor, bleibt das Modell erhalten und läuft ohne Bilder; das Dashboard meldet das (Aktion wiederholen versucht es erneut). Ohne festen Projektor im Eintrag (derzeit alle eingebauten Gemma-4-Einträge) kommt die Datei weiter vom Betreiber (Hugging-Face-Repository des Modells) und wird nicht per Hash geprüft. Das Ablegen im Modellordner braucht derzeit Administratorrechte.

- `/v1/chat/completions`: Inhaltsteile `{"type":"image_url","image_url":{"url":"data:image/png;base64,…"}}` (png, jpeg, webp, gif) in `user`-Nachrichten.
- `/v1/messages`: Blöcke `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"…"}}`.
- Nur eingebettete Bilder: URLs ergeben 400, denn die Zentrale lädt nichts aus dem Netz. Die Größe begrenzt `max_body_bytes`.
- Ohne bereiten Knoten mit Projektor antwortet die Zentrale mit 400 `model_has_no_vision`.

## Ollama-kompatible Endpunkte

Werkzeuge, die nur Ollama sprechen, laufen gegen KI-Basis: `OLLAMA_HOST=https://<zentrale>:8443` bzw. die Base-URL des Werkzeugs setzen und den API-Schlüssel als `Authorization: Bearer <Schlüssel>` hinterlegen (Schlüssel ist Pflicht, auch für `/api/tags`, `/api/show`, `/api/ps` und `/api/version`; nur `GET`/`HEAD /` antwortet ohne Schlüssel „Ollama is running“, Browser sehen dort das Dashboard). Die Aufrufe laufen über denselben Pfad wie `/v1/...` (Schlüssel, faire Warteschlange, Audit).

- Werkzeuge ohne Header- und CA-Unterstützung (nur `OLLAMA_HOST=http://host:11434`): optional, standardmäßig aus, Dashboard „Ollama-kompatibler Zugang“ im Netzwerk-Bereich. Unverschlüsselt, auf erlaubte Client-Netze und einen festen API-Schlüssel beschränkt, nur `/api/*`; siehe [docs/ollama-umstieg.md](docs/ollama-umstieg.md#werkzeuge-ohne-headerca).
- Unterstützt: `POST /api/chat` und `POST /api/generate` (streamend als NDJSON oder mit `stream: false`; `options` `temperature`, `top_p`, `top_k`, `min_p`, `num_predict`, `stop`, `seed`, `repeat_penalty`, `presence_penalty`, `frequency_penalty`; `format` `"json"` oder JSON-Schema), `POST /api/embed`, `POST /api/embeddings`, `GET /api/tags`, `POST /api/show`, `GET /api/ps`, `GET /api/version`.
- `images` (Base64) gehen wie bei `/v1/chat/completions` an Modelle mit Bildfähigkeit (siehe „Bilder“), sonst 400 `model_has_no_vision`.
- `tools` und `tool_calls` werden übersetzt; beim Streaming kommen die Aufrufe als eine Nachricht vor dem Abschluss.
- Modellverwaltung: `POST /api/pull` meldet für bereits bereitgestellte Modelle Erfolg (NDJSON `pulling manifest`, `success`, mit `stream: false` ein einzelnes `success`), lädt aber nichts; unbekannte Modelle ergeben 404 „nicht freigegeben“. `delete`, `create`, `copy`, `push`: 403 „Modellverwaltung erfolgt im KI-Basis-Dashboard.“
- `/api/tags` und `/api/show` melden `size` 0 (Größe liegt der Zentrale nicht vor) und als `modified_at` den Zeitpunkt, zu dem die Zentrale das Modell erstmals auflistete.

## Kommandozeile

Für Einzelentwickler gibt es Ollama-ähnliche Befehle, die gegen die Zentrale laufen (Adresse, Schlüssel und CA stammen aus der lokalen Installation oder aus Umgebungsvariablen):

| Befehl | Wirkung |
|---|---|
| `ki-basis ls` | bereite Modelle (Name, Größe, Status „bereit“ oder „Bereitschaft“; die Größe zeigt sich, solange das Modell geladen ist) |
| `ki-basis ps` | geladene Modelle mit geplanter Entladezeit |
| `ki-basis run <modell> [prompt]` | mit Prompt: eine Antwort streamen. Ohne Prompt: Chat im Terminal (`/bye` oder Strg+D beendet; mehrzeilige Eingabe zwischen `"""` und `"""`). Strg+C bricht nur die laufende Antwort ab (sie bleibt aus dem Verlauf), am leeren Prompt zeigt es nur den Hinweis zum Beenden. Kommt die Eingabe aus einer Pipe oder Datei, ist sie ein einziger Prompt; mit Prompt-Argument gilt „Prompt, Leerzeile, Eingabe“. Ein Prompt mit führendem `-` steht nach `--` (`run m -- "-1 plus 1"`). Lädt das Modell vorab und meldet „Modell wird geladen …“ beim Kaltstart |
| `ki-basis stop <modell>` | Modell entladen (`keep_alive 0`) und das Ergebnis nennen: „Entladen“, „bleibt geladen“ (andere nutzen es oder `keep_alive` ist aktiv) oder „bitte kurz warten“ (Begrenzung). Wirkt wie im Teambetrieb beschrieben nur auf Bei-Bedarf-Modelle |
| `ki-basis show <modell>` | Name, Quelle (Katalog oder Bibliothek), Repository, Datei, Quantisierung, Commit, SHA-256, Lizenz, Kontext und Fähigkeiten; die Katalogangaben nur mit Administratorschlüssel |
| `ki-basis pull <katalogmodell>` oder `ki-basis pull hf.co/<konto>/<repo>[:quant]` | Administrator. Ein Katalogmodell wird direkt bereitgestellt. Für Hugging Face zeigt der Befehl Repository, Datei, Größe, Commit, SHA-256 und Lizenz, fragt „Freigeben? [j/N]“ (`--yes` überspringt, `--datei <name.gguf>` wählt bei mehreren Treffern) und gibt genau diese Prüfsumme frei. Bei unbekannter Lizenz folgt die Frage „Lizenz unbekannt – trotzdem freigeben? [j/N]“; mit `--yes` geht das nur zusammen mit `--lizenz-unbekannt-ok`. Danach stellt `pull` das Modell auf dem Server bereit und zeigt den Fortschritt (Download, Prüfsumme, Start), bis `ki-basis run <modell>` antwortet. Bei mehreren Servern wählt `--geraet <server>` einen aus (ohne Angabe listet der Befehl sie). `--nur-freigeben` gibt nur frei. Strg+C beendet nur die Anzeige (bei einer Frage: abbrechen); der Server lädt weiter. Ohne Fortschritt über 30 Minuten endet `pull` mit Hinweis aufs Dashboard |
| `ki-basis rm <modellname>` | Administrator: entfernt ein Bibliotheksmodell aus dem Katalog (Rückfrage „[j/N]“, `--yes` überspringt). Wird es noch verwendet, nennt der Befehl die Server |
| `ki-basis login [--url <https-url>] [--ca <datei>]` | Einmalige Anmeldung ohne `sudo`: fragt den API-Schlüssel ohne Anzeige ab, prüft ihn bei der Zentrale (`GET /v1/models`) und speichert erst dann `access.json` und `ca.pem` im Benutzerverzeichnis (Linux `~/.config/ki-basis`, macOS `~/Library/Application Support/ki-basis`, Windows `%AppData%\ki-basis`; Datei `0600`). Ohne `--url` gilt die lokale Zentrale mit ihrer CA, falls lesbar. Mit `sudo ki-basis login --neuer-schluessel` legt der Befehl einen neuen Benutzerschlüssel (kein Administrator) an und speichert ihn für den aufrufenden Benutzer |
| `ki-basis logout` | löscht die gespeicherten Zugangsdaten des Benutzers |
| `ki-basis env [--shell bash\|powershell\|cmd]` | gibt `OPENAI_BASE_URL` (`…/v1`), `OPENAI_API_KEY`, `OLLAMA_HOST`, `SSL_CERT_FILE` und `NODE_EXTRA_CA_CERTS` aus, z. B. `eval "$(ki-basis env)"` für Editor- und Agent-Werkzeuge |

Jeder Befehl nimmt nur seine eigenen Optionen an (`ls` und `ps` keine `--yes`).

Verbindung: `KI_BASIS_URL` (Standard: `https://127.0.0.1:8443`, sonst Port aus der `config.json`), `KI_BASIS_API_KEY` und `KI_BASIS_CA` (Pfad der CA-Datei, Dashboard „Im Netzwerk freigeben“). Ohne diese Variablen gilt die Datei von `ki-basis login` (Reihenfolge: Umgebungsvariablen, Benutzerdatei, Installation; eine für andere lesbare Benutzerdatei wird abgelehnt). Danach liest der Befehl `access.json` und `pki/ca.crt` aus dem Datenverzeichnis der Zentrale (`--dir` oder `KI_BASIS_DIR`); das gelingt nur mit Administratorrechten (`sudo ki-basis ls`, unter Windows eine Konsole „Als Administrator ausführen“), weil die Dateien dem Dienstbenutzer gehören. Sonst nennt der Befehl, welche Variable zu setzen ist. `KI_BASIS_URL` muss `https://` nutzen; `http://` ist nur für `localhost` erlaubt (mit Warnung), damit der Schlüssel nie im Klartext übers Netz geht. Die TLS-Prüfung gegen die Installations-CA ist nie abschaltbar. `pull` und `rm` brauchen einen Administratorschlüssel.

### Modell in einem Schritt bereitstellen (Admin-API)

`POST /admin/models/{modell}/deploy` (Administratorschlüssel; Body optional: `{"device":"<id>","on_demand":true,"idle_seconds":300}`) bringt ein freigegebenes Katalog-, Bibliotheks- oder lokales Modell auf einen Server. Ohne `device` wird der einzige angemeldete Server genommen, bei mehreren antwortet `409 device_required` mit der Liste. Hat der Server das Modell als Hauptmodell, startet der Aufruf es (`202`, `status: starting`); sonst legt er einen Modellplatz an (`202`, `status: waiting_for_agent`, Standard „bei Bedarf laden“, `409 no_free_slot` ohne freien Platz). Ein neuer Platz startet das Modell selbst, sobald sein Server angemeldet ist (die Zentrale merkt sich den Start); ein zweiter Aufruf ist unschädlich und bei laufendem Modell antwortet er `200` mit `status: ready`. Lokale Modelle brauchen zusätzlich `existing_model` (Dateipfad auf dem Server). `GET /admin/models/{modell}/status` zeigt je Server `state` (`waiting_for_agent`, `downloading`, `verifying`, `starting`, `running`, `standby`, `error`), `downloaded`, `total` und den Fehlercode.

## Weitere Dokumentation

| Dokument | Inhalt |
|---|---|
| [BETRIEB.md](BETRIEB.md) | Betriebshandbuch: Schlüssel, Netzwerk, Server und Kapazität, Laufzeiten, Modelle, Überwachung, Sicherung, Aktualisierung, Anhang „Ohne GUI“ |
| [FEHLERCODES.md](FEHLERCODES.md) | Fehler der API und Fehlercodes der Agenten mit Maßnahmen |
| [UPGRADE.md](UPGRADE.md) | Reihenfolge und Schritte beim Aktualisieren |
| [GLOSSAR.md](GLOSSAR.md) | Einheitliche Begriffe |
| `CHANGELOG.md` | Verhaltensänderungen (im Repository) |
| `docs/open-webui.md` | Chat für Endanwender mit Open WebUI (im Repository) |
| `docs/updates.md` | Update-Prüfung und Release-Signatur (im Repository) |
| `docs/ollama-umstieg.md` | Umstieg von Ollama: Begriffe, Ports, Umgebungsvariablen (im Repository) |
| `validation/` | Browser-E2E-Suite (Ein-Klick, Skalierung, Fairness, Widerruf, Neustart), Tests mit echtem `claude -p` und OpenAI-Python-SDK (`clients.cjs`, wöchentlich gegen die neuesten Versionen), GPU-Checkliste und aufgezeichnete Open-WebUI-Anfragen (im Repository) |
| `docs/dev/` | Verlaufs- und Entwicklerdokumente (im Repository), außerdem `ARCHITECTURE.md` und `CONTRIBUTING.md` |
