# Änderungsprotokoll

Verhaltensänderungen seit Commit `84cc728` (Stand 01.12.2026). Das Umstellen einer bestehenden Installation beschreibt [UPGRADE.md](UPGRADE.md). Fehlerbedeutungen: [FEHLERCODES.md](FEHLERCODES.md). Begriffe: [GLOSSAR.md](GLOSSAR.md).

## Auskunft über Modelle und Schutz laufender Importe

- **`GET /v1/models/{modell}/capabilities`** meldet Bildunterstützung, Plätze, Kontext und Grenzen eines Modells. Anwendungen erkennen damit vor der ersten Anfrage, ob sie Bilder schicken können.
- **Import-Reservierung** (`/v1/import-leases`): Solange eine Anwendung einen Import angemeldet hat, wird ein laufendes Modell nicht versehentlich angehalten oder neu gestartet (409 `import_running`, im Dashboard mit Bestätigung möglich). Datenbankschema 10.
- **Gemeinsame Fehlernamen**: Jede Fehlerantwort trägt zusätzlich den Header `X-Error-Code`. Der `code` im Body ändert sich nicht.

## Audit-Schutz vor Fluten und Zeitüberschreitungen

- **Anfragen ohne gültigen Schlüssel** schreiben keine Einzelzeilen mehr ins Audit: ein Ereignis `auth.rejected_summary` (Anzahl `count`, bis zu 10 `source_ips`) pro Minute. Mehr als 20 Fehlversuche pro Minute und Quelladresse ergeben 429 `too_many_auth_failures` mit `Retry-After`, ohne Datenbankzugriff. Widerrufene Schlüssel (`key_revoked`) werden weiter einzeln erfasst.
- **Zeitüberschreitung sperrt nicht mehr dauerhaft**: Läuft ein Audit-Schreibvorgang in eine Zeitgrenze (Warten auf die Sperre, Datenbanksperre), scheitert nur diese Anfrage mit 503; erst echte Schreib- oder Integritätsfehler sperren das Gateway bis zum Neustart.
- **Sicherung blockiert keine Audit-Schreibvorgänge mehr** (`VACUUM INTO` über eine eigene Lese-Verbindung).
Offene Modellbibliothek: GGUF von Hugging Face mit Freigabe

- **Modell von Hugging Face**: Im Dashboard (Einrichten und „Modell hinzufügen“) gibt der Administrator `hf.co/<konto>/<repo>:<quant>` oder `<konto>/<repo>` plus Dateiname ein. Die Zentrale löst die Referenz über die Hugging-Face-API auf (Datei zur Quantisierung, Commit, Größe, SHA-256 aus dem LFS-Zeiger, Lizenz) und zeigt sie als „ungeprüft“ an. Nach ausdrücklicher Bestätigung der SHA-256 wird das Modell mit festem Commit gespeichert (Datenbankschema 7) und erscheint wie ein Katalogmodell (`source: huggingface`). Mehrere Treffer, fehlende LFS-Prüfsumme, geteilte Dateien und gesperrte Repositories werden abgelehnt.
- **Agent**: Das Modell trägt `hub: true`; der Agent prüft Repository, Datei, Commit und Größe strikt und lädt nur von Hugging Face mit SHA-256-Prüfung. Agenten ohne dieses Update lehnen solche Modelle als `invalid_model` ab.
- **Ollama**: `/api/pull hf.co/<repo>:<quant>` meldet für freigegebene Modelle Erfolg (und die Ollama-Namen funktionieren bei chat/generate), sonst 403. Bilder (Projektor) werden für diese Modelle nicht unterstützt.

## Eigene GGUF-Dateien: Kopie statt Direktzugriff

- **Pfadprüfung**: Pfade, die die Zentrale für ein eigenes Modell setzt, müssen absolut sein und auf `.gguf` enden. Der Agent meldet nur reguläre `.gguf`-Dateien (kein Symlink) mit GGUF-Kopf; sonst genau einen Fehlercode `local_model_unusable` ohne Name und Größe (kein Dateisystem-Orakel). Gleiches gilt für die Agent-Oberfläche.
- **Kopie nach Freigabe**: Nach der Freigabe kopiert der Agent die Datei in seinen privaten Modellordner und hasht dabei die Kopie; die Engine lädt nur die Kopie. Ein späteres Austauschen des Originals wirkt nicht. Zu wenig Platz: `local_copy_disk_full`.
- **Dauerhafte, geprüfte Kopie**: Die Kopie wird vor dem Umbenennen synchronisiert und mit einem Prüfmarker versehen; ohne Marker wird sie beim Start neu gehasht. Das Kopieren erscheint als eigener Zustand „Wird kopiert“, ohne Fortschritt über 2 Minuten endet es mit `local_copy_stalled`, sonstige Fehler mit `local_copy_failed`. Das Original darf nach der Prüfung gelöscht werden.
- **Aufräumen**: Beim Start werden Reste (`local-*.part`, über 7 Tage alte `*.part`) entfernt; nicht mehr genutzte Modelldateien werden gelöscht, das aktuelle und das vorherige Modell jedes Platzes bleiben. Der Platzcheck lässt 2 GiB Reserve frei und zählt laufende Übertragungen anderer Plätze mit.
- **Keine Sidecar-Projektoren**: `*mmproj*.gguf` neben eigenen Modellen werden nicht mehr geladen; eigene Modelle laufen ohne Bilder. Katalog-Projektoren (mit SHA-256) bleiben.

## Updates ohne Terminal: Prüfung und Versionsabweichung

- **Versionsabweichung**: Agenten melden `agent_version`; die Serverliste markiert Agenten, deren Version von der Zentrale abweicht.
- **Update-Hinweis**: Die Zentrale prüft höchstens täglich ein signiertes Release-Manifest (Ed25519) und zeigt „Version X verfügbar“ mit Download-Links. Nur aktiv, wenn Schlüssel und URL einkompiliert sind; im Dashboard abschaltbar. Es wird nichts installiert. Einrichtung: [docs/updates.md](docs/updates.md).

## Dashboard zeigt die tatsächlich genutzte Engine

- **Backend und GPU-Schichten je Server**: Der Agent liest aus dem Startlog von `llama-server`, wie viele Modellschichten wirklich auf der GPU liegen, und meldet `gpu_layers`/`total_layers`. Die Übersicht zeigt z. B. „Backend: Vulkan (33/33 Schichten auf GPU)“. Unter Linux wird bei NVIDIA nun der laufende Vulkan-Build als Backend gemeldet statt CUDA. Dafür startet der Agent `llama-server` mit `--log-verbosity 4`.
- **CI**: Der Job `gpu-vulkan` prüft den GPU-Pfad mit einer Software-Vulkan-GPU (lavapipe). Mit `KI_BASIS_ASSUME_VULKAN=1` plant der Agent so, als gäbe es eine Vulkan-GPU; für Tests gedacht.

## Katalog: fester Bildprojektor

- **Projektor im Katalog**: Ein Katalogeintrag kann einen `mmproj` (Dateiname, SHA-256, Größe) festlegen. Der Agent lädt ihn nach dem Modell im selben Auftrag, prüft die SHA-256 und legt ihn als `<sha>.mmproj.gguf` neben das Modell. Scheitert nur der Projektor, bleibt das Modell erhalten; Report-Feld `vision_note` = `mmproj_failed`, das Dashboard meldet fehlende Bildunterstützung. Die eingebauten Gemma-4-Einträge tragen noch keinen Projektor (Pins fehlen).

## Kompatibilitätsfix: Zertifikate mit ECDSA P-256

- **Windows, macOS und Browser erreichen die Zentrale**: CA, Gateway- und Knotenzertifikate entstehen jetzt mit ECDSA P-256 statt Ed25519. Schannel (PowerShell, .NET), SecureTransport und Browser unterstützen Ed25519 in TLS nicht und brachen mit `HandshakeFailure` ab.
- **Bestehende Installationen**: Ed25519-Dateien werden weiter geladen, alte Agenten mit Ed25519-CSR weiter angenommen. Eine vorhandene Ed25519-CA bleibt für Linux-/Go-Clients nutzbar, Windows- und Browser-Clients brauchen eine neue CA ([UPGRADE.md](UPGRADE.md#zertifikate-ecdsa-statt-ed25519)). Die Zentrale warnt beim Start im Log.

## Ollama-Werkzeuge ohne Header und CA (optional)

- **Ollama-kompatibler Zugang**: Neue Einstellung im Netzwerk-Bereich des Dashboards, standardmäßig aus. Eingeschaltet öffnet die Zentrale zusätzlich einen unverschlüsselten HTTP-Port (11434), der nur `/api/*` und `GET`/`HEAD /` bedient. Pflicht sind erlaubte Client-Netze (CIDR, nicht `/0`) und ein bestehender Schlüssel ohne Administratorrechte, dem alle Anfragen ohne eigenen Bearer-Header zugerechnet werden (Warteschlange, Audit, Widerruf). Andere Netze erhalten 403, ein widerrufener Schlüssel 401.

## Windows: „Diesen Rechner verwenden“ funktioniert wieder

- **Gezielter Dienststart**: Dashboard-Aktionen starten den Agent-Dienst mit dem Argument `on-demand`; nur der Rechnerstart beendet den Dienst bei fehlender `agent.json` oder gesetztem `autostart.off` sofort. Zuvor entstand beim ersten Verbinden keine Agent-UI-Sitzung.

## Sicherheitsfix: Rechteausweitung unter Windows

- **LocalService darf den Agent-Dienst nicht mehr umkonfigurieren**: Die Dienst-ACL vergibt an LocalService nur noch Abfragen und Starten (kein `SERVICE_CHANGE_CONFIG`); sonst hätte die netzexponierte Zentrale `binPath` oder Konto ändern und SYSTEM werden können. Der Agent-Dienst steht fest auf automatischem Start; „Autostart“ ist die Datei `autostart.off` im Datenordner.

## Ollama: Modellverwaltung

- **`/api/pull`** meldet für bereitgestellte Modelle Erfolg ohne Download (unbekannt: 404); **`delete`, `create`, `copy`, `push`**: 403 mit Hinweis aufs Dashboard. `/api/tags` und `/api/show` zeigen `modified_at` als erstes Auflisten statt 1970; `size` bleibt 0.

## WP4: Ollama-Kompatibilität vervollständigt

- **Neue Pfade**: `POST /api/show` (Details, `general.context_length`, `capabilities` `completion`/`vision`/`embedding`), `GET /api/ps` (bereite Modelle), `POST /api/embeddings` (alte Form mit `prompt`) sowie `GET`/`HEAD /` mit „Ollama is running“ ohne Schlüssel; Browser (`Accept: text/html`) sehen weiter das Dashboard.
- **`tools` in `/api/chat`**: Werkzeugdefinitionen, `tool_calls` und Werkzeugergebnisse (`role: tool`) werden übersetzt; beim Streaming kommen die Aufrufe wie bei Ollama als eine Nachricht vor dem Abschluss.
- **Audit**: `ignored_fields` nennt höchstens 16 Namen, der Rest steht als `+N`.

## WP5: Bilder (Vision)

- **Bildeingabe**: `/v1/chat/completions` (`image_url` als `data:`-URI) und `/v1/messages` (`image`-Block mit Base64-Quelle) nehmen Bilder an; URLs ergeben 400, die Zentrale lädt nichts nach. Liegt neben der Modelldatei eine `mmproj`-GGUF, startet der Agent die Engine mit `--mmproj` und meldet `vision` im Report. Fehlt ein bereiter Knoten mit Projektor, antwortet die Zentrale mit 400 `model_has_no_vision`.

## Minimale Ollama-API

- **`/api/chat`, `/api/generate`, `/api/embed`, `/api/tags`, `/api/version`**: Übersetzung auf den Chat- und Embedding-Pfad (Schlüssel, Warteschlange, Audit unverändert), Streaming als NDJSON. `images` werden wie Bild-Inhaltsteile behandelt; andere `/api/*`-Pfade 404.

## Loop 4: Tests mit echten Clients (Stand 05.12.2026)

- **Tolerantes `/v1/messages` für Claude Code** (CLI 2.1.337): unbekannte Felder der obersten Ebene werden verworfen und nur dem Namen nach als `ignored_fields` im Audit vermerkt; `/v1/messages/count_tokens` liefert eine Schätzung nach Zeichenzahl statt 404 `not_supported`.
- **Tolerantes `/v1/chat/completions` und `/v1/completions`**: unbekannte Felder der obersten Ebene (z. B. `logprobs`, `top_logprobs`, `functions`, `prediction`, `modalities`) ergeben kein 400 mehr, sondern werden nicht an die Engine weitergegeben und als `ignored_fields` im Audit genannt. Streng bleiben `messages`, `tools`, `response_format` und die Werte bekannter Felder; `/v1/embeddings` lehnt unbekannte Felder weiterhin ab.
- **Embeddings mit `encoding_format` `base64`** (Standard der OpenAI-SDKs) zusätzlich zu `float`.
- **Ein-Klick-Agent übersteht den Neustart (Linux)**: Der lokale Agent läuft als eigener Dienst (`ki-basis-agent.service`, per polkit gestartet und für den Autostart aktiviert) statt als Kindprozess der Zentrale; die Serverkarte bietet „Agent auf diesem Rechner starten“.
- **Widerruf wirkt auf Wartende**: ein widerrufener Schlüssel wird auch am Slot-Vergabepunkt geprüft; wartende Anfragen enden mit 401 `key_revoked`.

- **Echte Clients im E2E** (`validation/e2e/clients.cjs`, `clients_openai.py`, CI-Job `e2e`): die installierte `claude -p` (CLI 2.1.337, leere Umgebung) und das OpenAI-Python-SDK (`chat.completions`, `completions`, `embeddings` ohne `encoding_format`) laufen gegen die echte Zentrale. Erwartet wird eine Antwort oder 400 `context_too_large`, nie `invalid_request`; jeder Fehlschlag nennt Client, Fall und Grund. Ein wöchentlicher geplanter Lauf (montags) nimmt die neueste CLI und das neueste SDK, damit neue Client-Felder früh auffallen.
- **E2E-Aufräumen**: `one_click.cjs` beendet den Agenten mit `pkill -f -- …` (vorher wurde `--dir` als Option gelesen und Agent-Prozesse blieben bestehen); der CI-Job prüft zum Schluss, dass kein `agent-ui`-Prozess übrig ist.

## Loop 3: Ein Klick, Embeddings, präzise Fehler (Stand 05.12.2026)

- **„Diesen Rechner verwenden“**: Auf demselben Rechner genügt ein Dashboard-Tab ohne Verbindungsdatei und ohne Agentenfenster; die Zentrale meldet den lokalen Agenten an und startet ihn bei Bedarf. Der erste Server braucht 8 Klicks einschließlich Datei-Freigabe (E2E `validation/e2e/one_click.cjs`).
- **`POST /v1/embeddings` und `POST /v1/completions`**: Embeddings aus einer lokalen Embedding-GGUF-Datei (Alias `local-embedding-gguf`, Engine mit `--embeddings`; trägt die Datei keinen Pooling-Typ, startet der Agent mit `--pooling mean`); `encoding_format` nur `float`. Beide Endpunkte nutzen Schlüssel, faire Warteschlange und Audit wie der Chat.
- **Präzise deutsche Fehler** mit stabilen Codes: richtiges `param` (fehlendes `model`, `presence_penalty`, kaputtes JSON mit Zeile und Spalte, Bildinhalte `messages[i].content[j]`), deutsche Meldungen, `model_not_found` nennt bis zu 10 bereite Modelle. Der Hinweis bei 405 nennt den echten Gateway-Port.
- **Schlüsselwiderruf wirkt auf die Warteschlange**: Wartende Anfragen des Schlüssels enden sofort mit 401 `key_revoked` (Audit `request.rejected`, Ergebnis `key_revoked`); bereits laufende Antworten laufen zu Ende. Vorher wurden wartende Anfragen noch beantwortet.
- **Audit-Felder `model_commit` und `model_sha256`** in `inference.accepted` (additiv, `omitempty`): die tatsächlich geladene Modelldatei. Für eigene GGUF-Dateien lautet die Revision `local-<sha12>` statt der Katalogrevision.
- **Linux mit NVIDIA über Vulkan**: Der Prüfschritt meldet fehlenden Loader (`libvulkan1`, `vulkan-loader`) und fehlenden NVIDIA-ICD (`nvidia_icd.json`) mit Installationshinweis, statt still auf die CPU zu fallen. Messung auf echter Hardware: `validation/gpu/run.sh` und Checkliste in `validation/gpu/README.md` (nicht in CI prüfbar).
- **Dashboard**: Das Clients-Panel übernimmt die Adresse nach „Im Netzwerk freigeben“ sofort; der Modellschritt des Assistenten zeigt die Auswahl; die GPU-Wahl bleibt beim Fortsetzen erhalten; das Agentenfenster meldet verbrauchte Verbindungsdateien und Nicht-GGUF-Dateien genau.
- **E2E erweitert** (`validation/e2e/scale.cjs`, CI-Job `e2e`): zweiter Agent für dasselbe Modell, Fairness mit zwei Schlüsseln (p50 des kleinen Schlüssels unter 50 % des Maximums des großen), Widerruf mit wartenden Anfragen (401 `key_revoked`, laufende enden mit 200), Neustart der Zentrale bei laufenden Agenten (erste 200 unter 15 s), 375-px-Layout ohne horizontales Scrollen. Die Hilfsfunktion `createApiKey` liest nicht mehr den alten Schlüssel.
- **Dokumentation**: [docs/ollama-umstieg.md](docs/ollama-umstieg.md) um Embeddings, Completions und eine Vergleichstabelle ergänzt; README, BETRIEB und FEHLERCODES nachgezogen.

## Loop 2: Validierung (Stand 02.12.2026)

- **Browser-E2E-Suite** (`validation/e2e/`, CI-Job `e2e`): echte Zentrale, Agent und `llama-server` (b12900-CPU-Laufzeit, TinyStories-Testmodell) in Chromium: Anmeldung nur mit Schlüssel, erste Antwort auf einem Rechner mit eigener GGUF-Datei, API-Schlüssel, Kapazität, Clients-Snippet (Gateway-Adresse, `x-api-key` auf `/v1/messages`), Netzwerkfreigabe. Aufgezeichnete Open-WebUI-Anfragen (`validation/openwebui/payloads/`) laufen gegen die echte Engine.
- **`POST /v1/messages`**: 400-Fehler nennen das fehlerhafte Feld in Meldung und `param` (z. B. `temperature`, `messages[1]`); Feldnamen mit ungewöhnlichen Zeichen werden nie zurückgegeben.
- **„Testantwort prüfen“** gilt jeden nicht leeren generierten Text als Erfolg, auch bei `finish_reason` `length` (reine Completion-Modelle); die Meldung nennt den Stoppgrund.
- **Dokumentation**: `x-api-key` auf `/v1/messages` korrigiert, Feldliste in der README ergänzt, neue Seite [docs/ollama-umstieg.md](docs/ollama-umstieg.md).

## Phase 1 (Stand 02.12.2026)

Für Betreiber, die nicht am Terminal arbeiten wollen: die Dinge, die bisher von Hand erledigt wurden, laufen jetzt im Dashboard. Umstellung: [UPGRADE.md](UPGRADE.md#von-phase-0-auf-phase-1-datenbank-schema-v4).

- **Laufzeit-Download**: Der Agent lädt `llama-server` (llama.cpp b12900, feste SHA-256, nur `github.com`, `objects.githubusercontent.com`, `release-assets.githubusercontent.com`) selbst. Linux mit NVIDIA oder AMD erhält den Vulkan-Build, weil llama.cpp für Linux keine fertigen CUDA- oder ROCm-Archive liefert; ROCm bleibt ein manueller Import. Neuer Zustand `runtime_downloading`, neue Codes `runtime_unsupported`, `runtime_download_failed`, `runtime_hash_mismatch`. Manuell importierte Laufzeiten werden nie ersetzt. ([BETRIEB.md](BETRIEB.md#laufzeiten-llamacpp))
- **API-Schlüssel im Dashboard** (Datenbank, nur Hash): Besitzer je Schlüssel, Widerruf, Administrator- und Anwendungsschlüssel. Die Identität ist an den Schlüssel gebunden: `user_id` im Audit ist der Besitzer; `X-User-ID` ist **optional** und erscheint als `sub_user`. Neue Codes `key_managed_by_config`, `last_admin_key`. Das Dashboard-Feld „Benutzer-ID“ ist optional. ([BETRIEB.md](BETRIEB.md#api-schlüssel-und-identität))
- **Netzwerkfreigabe im Dashboard** (`POST /admin/settings/network`): Hosts, Port, neues Zertifikat, CA-Download. Die Firewall des Rechners müssen Sie selbst öffnen. Codes `port_in_use`, `managed_by_config_file`. ([BETRIEB.md](BETRIEB.md#netzwerk-freigeben))
- **Panel „Claude Code verbinden“**: kopierfertige Einstellungen (`settings.json`, bash/zsh, PowerShell) und OpenAI-kompatible Vorlagen.
- **Kapazität ändern** im Dashboard (`POST /admin/nodes/{id}/capacity`), wirksam mit dem nächsten Heartbeat; Audit `node.capacity_changed`.
- **Dienste und Installer**: `ki-basis service install|uninstall zentrale|agent`, `ki-basis open`, Pakete (MSI, pkg, deb, rpm, tar.gz) aus `release.yml`. Signierung nur mit hinterlegten Geheimnissen (Liste in [BETRIEB.md](BETRIEB.md#dienste-und-installer)); sonst `-unsigned`. Übernahme eines `quickstart`-Verzeichnisses mit `--migrate-from`.
- **`--cache-reuse 256`** bei jedem Engine-Start: Wiederverwendung von Prompt-Cache-Blöcken bei verschobenen Prompts.
- **Schema v4** (Tabellen `api_keys`, `settings`). Kein Downgrade; vor der Migration entsteht `<Datenbank>.pre-v4.bak`. Sicherungen enthalten Schlüssel und Einstellungen.
- **Tolerantes Lesen von Agentenberichten**: Die Zentrale ignoriert unbekannte Felder und bildet unbekannte Zustände, Fehlercodes (`unknown_error`) und Backends auf neutrale Werte ab. Die Reihenfolge Zentrale vor Agenten bleibt trotzdem nötig, weil ältere Zentralen streng prüfen.
- **Dokumentation**: Ein Weg „Erste Schritte“ ohne Terminal in [README.md](README.md); Betriebshandbuch mit Anhang „Ohne GUI“ ersetzt `FIRST-SERVER.md`, `DASHBOARD-SETUP.md`, `SETUP-ASSISTENT.md`, `AGENT-SETUP.md`; Verlaufsdokumente liegen unter `docs/dev/`; neues Rezept `docs/open-webui.md`. Das macOS-Vorschaupaket und die Piloten-ZIPs enthalten nur noch die gepflegten Dokumente.

## Seit Stand 84cc728

### Inkompatible oder spürbare Änderungen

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

### Gateway und API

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

### Agent und Engine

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

### Katalog

- **Gemma-4-Familie** statt nur Gemma 4 26B A4B: `gemma-4-e2b`, `gemma-4-e4b`, `gemma-4-12b`, `gemma-4-26b-a4b` (Standard) in der Klasse `standard`, `gemma-4-31b` in der Klasse `gross`, jeweils aus Googles offiziellen QAT-Q4_0-GGUF-Repositories.
- **Modellklassen** `standard` und `gross`, Mindestanforderungen an RAM/VRAM und empfohlener Kontext pro Slot je Eintrag.
- **`catalog.local.json`**: Der Betreiber ergänzt eigene Einträge; Gateway und Agent laden dieselbe Datei (`--catalog <Pfad>`). Die Datei darf unter Linux/macOS nicht für Gruppe oder andere beschreibbar sein.

### Dashboard

- Start-Einstellungen Slots und Kontext pro Slot (Automatisch, 8k, 32k, 64k, 128k).
- Serverkennzahlen: Backend, GPU, RAM, VRAM, Slots × Kontext, Aktiv/Kapazität, Wartend, Tempo, Engine-Version; Hinweise „Speicher knapp – Profil reduziert“ und „N Instanzen (pro GPU)“.
- Skalierungshinweis je Modell (Auslastung, Warteschlange, bereite Server).
- Katalog nach Klasse mit Warnung, wenn ein Server die Mindestanforderungen nicht erfüllt.
- Aktualisierung alle 10 Sekunden bei geöffnetem Tab.

### Nicht geändert

- Eine Anfrage wird nie automatisch wiederholt; es gibt keinen stillen Modellwechsel.
- Das Audit speichert weiterhin keine Inhalte.
- Statische Engines außerhalb von Agenten sind unverändert nutzbar (Kapazität aus der Konfiguration, Kontext der Zentrale unbekannt, daher kein Kontext-Routing).
