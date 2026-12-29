# Fehlercodes

Zwei Gruppen: Fehler, die API-Clients vom Gateway erhalten, und Fehlercodes, die Agenten im Server-Report melden. Begriffe: [GLOSSAR.md](GLOSSAR.md).

## 1. Fehler der API (Clients)

### Format

- **OpenAI-Endpunkte** (`/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/models`, `/v1/status`): `{"error": {"message": …, "type": "gateway_error", "param": null, "code": "<code>"}}`.
- **`/v1/messages`**: `{"type": "error", "error": {"type": "<anthropic-typ>", "message": …, "param": …}}`. Dort gibt es **kein** `code`-Feld; `param` nennt bei 400 das fehlerhafte Feld (wie bei `/v1/chat/completions`). Der Typ folgt dem Status: 400/415/422 `invalid_request_error`, 401 `authentication_error`, 403 `permission_error`, 404 `not_found_error`, 413 `request_too_large`, 429 `rate_limit_error`, 503 `overloaded_error`, sonst `api_error`. Der genaue Code steht im Audit (Feld Ergebnis).
- **Gemeinsamer Name**: Jede Fehlerantwort nennt im Header `X-Error-Code` einen Namen, den alle Varianten der Zentrale gleich verwenden. Der `code` im Body bleibt unverändert und ist oft genauer; auf `/v1/messages` ist der Header der einzige Code. Zuordnung siehe [Gemeinsame Namen](#gemeinsame-namen-x-error-code).
- Jede Antwort enthält `X-Request-ID`; mit ihr lässt sich der Vorgang im Audit finden.
- Fehlermeldungen enthalten nie Prompt-Inhalte oder rohe Engine-Texte.

### Tabelle

| Status | `code` | Ursache | Maßnahme des Betreibers |
|---|---|---|---|
| 401 | `invalid_api_key` | `Authorization: Bearer <key>` fehlt oder der Key ist nicht in `keys`. `x-api-key` gilt nur auf `/v1/messages`. | Key prüfen; bei Claude Code `ANTHROPIC_AUTH_TOKEN` oder `ANTHROPIC_API_KEY` setzen (beide gelten auf `/v1/messages`). Neuen Schlüssel im Dashboard (Bereich „API-Schlüssel“) erzeugen; bei Konfigurationsdatei-Betrieb mit `keygen` und Hash. Einzelne 401 ohne gültigen Schlüssel stehen nicht im Audit, sondern gesammelt als `auth.rejected_summary` (höchstens einmal pro Minute, mit Anzahl und bis zu 10 Quell-IPs). |
| 429 | `too_many_auth_failures` | Mehr als 20 Anfragen ohne gültigen Schlüssel pro Minute von derselben Quelladresse (`RemoteAddr`; hinter einem Reverse-Proxy zählt dessen Adresse, `X-Forwarded-For` wird nicht ausgewertet). Anfragen mit gültigem Schlüssel sind nicht betroffen. Header `Retry-After`. | Schlüssel des Clients korrigieren; Angriffe an der Firewall oder am Proxy sperren. |
| 400 | `invalid_user_id` | `X-User-ID` ist mehrfach gesetzt oder hat ein ungültiges Format (1–128 Zeichen: Buchstaben, Ziffern, `._:-`; Beginn mit Buchstabe oder Ziffer). Der Header ist optional; ein leerer Header gilt als nicht gesetzt. | Genau einen gültigen Header senden oder ihn weglassen. Die Identität im Audit ist der Besitzer des Schlüssels. |
| 415 | `invalid_content_type` | `Content-Type` ist nicht `application/json`. | Client korrigieren. |
| 400 | `invalid_request` | Unbekannte Felder, ungültige Werte, nicht unterstützte Inhalte (Bilder, Dokumentblöcke), `n` ungleich 1, Ausgabelimit außerhalb von `max_output_tokens`, ungültige Tool-Definition. Auch ein von der Engine mit 400 abgelehnter Request, der kein Kontextproblem ist. | Anfrage prüfen. Die Meldung und das Feld `param` nennen das fehlerhafte Feld (bei `/v1/messages` z. B. `temperature` oder `messages[2]`); den Wert und unbekannte, ungewöhnlich benannte Felder gibt die Zentrale nie zurück. Bei kaputtem JSON nennt die Meldung Zeile und Spalte (nie den Inhalt); Bilder liefern `param` `messages[i].content[j]`. Fehlt `param`, nennt die Meldung nur allgemein Ungültiges: Probeanfrage mit minimalem Body senden. |
| 413 | `invalid_request` | Body größer als `max_body_bytes`. | `max_body_bytes` erhöhen (Maximum 16 MiB) oder den Client Kontext verkleinern lassen. Für Claude Code siehe [README.md](README.md#claude-code-verbinden). |
| 400 | `user_mismatch` | Chat, Completions: das Body-Feld `user` weicht vom gesetzten `X-User-ID` ab. | Feld `user` weglassen oder identisch setzen. |
| 404 | `model_not_found` | Der Modellalias existiert nicht (weder statisch noch von einem Agenten). | Die Meldung nennt bis zu 10 bereite Modelle (nur für angemeldete Aufrufer); sonst `GET /v1/models` prüfen und Alias abgleichen. |
| 400 | `model_not_embedding` | `/v1/embeddings` auf ein Modell, das kein Embedding-Modell ist. | Die Meldung nennt die bereiten Embedding-Modelle (z. B. `local-embedding-gguf`). |
| 400 | `model_has_no_vision` | Bild in der Anfrage, aber kein bereiter Server dieses Modells hat eine Projektor-Datei. | Ein Modell mit `mmproj`-Datei neben der Modelldatei verwenden (README, Abschnitt Bilder); der Agent meldet dann „vision“. |
| 400 | `model_is_embedding` | Chat oder Completions auf ein Embedding-Modell. | Ein Chat-Modell wählen; Embedding-Modelle nur über `/v1/embeddings`. |
| 401 | `key_revoked` | Der Schlüssel wurde widerrufen, während die Anfrage in der Warteschlange wartete. Bereits laufende Antworten laufen zu Ende. | Neuen Schlüssel verwenden. Audit: `request.rejected`, Ergebnis `key_revoked`. |
| 404 | `import_lease_not_found` | Die Import-Reservierung wurde beendet, vom Betreiber entfernt oder gehört einem anderen Schlüssel. | Bei Bedarf eine neue anlegen. |
| 429 | `too_many_import_leases` | Der Schlüssel hält schon 32 Import-Reservierungen. Header `Retry-After: 30`. | Alte Reservierungen beenden oder als Betreiber entfernen ([BETRIEB.md](BETRIEB.md#laufende-importe)). |
| 404 | `not_found` | Unbekannter Endpunkt. | Nur die dokumentierten Endpunkte verwenden. |
| 413 | `request_too_large` | Nur über einen ausgehenden Agenten (Tunnel): der Body überschreitet die Tunnelgrenze von 16 MiB. Der Knoten gilt dadurch nicht als gestört. | Kontext verkleinern lassen; `max_body_bytes` unter 16 MiB halten. |
| 429 | `model_busy` | Alle Slots sind belegt und die Warteschlange ist voll (`queue_max`), das Limit dieses Keys ist erreicht (`queue_max_per_key`) oder die Wartezeit ist abgelaufen (`queue_wait_seconds`). Auch ein statischer Knoten, der nach 3 Fehlern in Folge 30 Sekunden pausiert, sowie ein voll belegter Tunnel zu einem ausgehenden Agenten führen zu Wartezeit und gegebenenfalls zu 429. Header `Retry-After: 5`. | Später wiederholen. Dauerhaft: mehr Slots oder Knoten ([BETRIEB.md](BETRIEB.md)), Limits anpassen. |
| 503 | `model_unavailable` | Für das Modell ist kein bereiter Knoten vorhanden (Agent offline, Lease abgelaufen, Engine nicht bereit, widerrufen). Header `Retry-After: 30`. Wartende Anfragen enden sofort so, wenn das letzte Replikat ausfällt. | Dashboard: Zustand der Knoten und Fehlercode im Report ([Abschnitt 2](#2-fehlercodes-der-agenten-reporterror)). |
| 503 | `model_loading`, `insufficient_memory_slot` | Ein Modell „bei Bedarf“ (Standby) lädt noch oder findet keinen Speicher. Der Agent wartet wie Ollama, bis das Modell geladen ist (Standard 10 Minuten, am Agenten per `KI_BASIS_LOAD_TIMEOUT_SECONDS` änderbar); die Anfrage bleibt so lange offen, bei `stream:true` kommen die Header erst mit dem ersten Byte. Die Zentrale bevorzugt Knoten mit laufender Engine und weicht bei dieser 503 einmal auf einen anderen Knoten aus, sofern einer frei ist. Erst nach Ablauf der Ladewartezeit erreicht die 503 den Client, Header `Retry-After: 10`. `timeout_seconds` der Zentrale muss die Ladezeit plus Antwortzeit abdecken. | Später wiederholen; Ladezeit bei großen Modellen auf langsamen Platten erhöhen. |
| 503 | `shutting_down` | Die Zentrale wird beendet; wartende und neue Anfragen werden abgewiesen. Header `Retry-After: 10`. | Nach dem Neustart wiederholen. Laufende Anfragen dürfen bis `timeout_seconds` (höchstens 10 Minuten) zu Ende laufen. |
| 499 | `client_cancelled` | Der Client hat die Verbindung geschlossen, während die Anfrage wartete. Im Audit sichtbar; der Client sieht die Antwort meist nicht mehr. | Keine, außer der Client bricht unerwartet ab (Client-Timeout kürzer als die Wartezeit). |
| 400 | `context_too_large` | Der Prompt passt in keinen verfügbaren Slot (Schätzung des Gateways gegen den gemeldeten Kontext pro Slot) oder die Engine meldet Kontextüberlauf. Kein `Retry-After`. | Der Client muss verdichten (Claude Code „compact“) oder der Kontext pro Slot muss steigen ([BETRIEB.md](BETRIEB.md#kontext-pro-slot-und-speicher)). |
| 503 | `internal_error` | Unerwarteter Fehler in der Warteschlange. Header `Retry-After: 30`. | Zentrale-Log prüfen; Fehler melden. |
| 503 | `audit_unavailable` | Der Audit-Speicher ist ausgefallen. Die Zentrale nimmt bis zur Behebung und einem Neustart keine Anfragen mehr an. | Datenträger und Datenbank prüfen, Zentrale neu starten, `audit-verify` ausführen. |
| 502 | `upstream_unavailable` | Engine oder Agent waren nicht erreichbar. | Knoten prüfen. Nach 3 Fehlern in Folge pausiert der Knoten (dynamisch 5 s, statisch 30 s, danach eine Probeanfrage). |
| 502 | `upstream_rejected` | Die Engine antwortete mit einem anderen Fehlerstatus (nicht 400/413). | Engine-Version und Parameter prüfen; die Engine-Ausgabe wird absichtlich nicht protokolliert. |
| 502 | `invalid_upstream` | Die Engine lieferte eine unlesbare oder zu große Antwort (über 16 MiB) beziehungsweise keinen SSE-Stream. | Engine-Version prüfen (llama.cpp ab b8000 oder 1.0.0). |
| 502 | `stream_interrupted` | Der Upstream-Stream brach nach Antwortbeginn ab, lieferte ungültige Ereignisse oder 60 Sekunden keine Daten. Im Stream erscheint ein Fehlerereignis ohne `[DONE]`. | Der Client muss die Anfrage neu stellen; es gibt keine automatische Wiederholung. Bei Wiederholung die Engine-Leistung prüfen. |
| 504 | `timeout_or_cancelled` | `timeout_seconds` überschritten oder Abbruch, bevor die Engine antwortete. | Auf CPU: `timeout_seconds` erhöhen, kleineren Kontext verwenden oder einen GPU-Knoten ergänzen. |
| 500 | `internal_error` | Die Upstream-Anfrage konnte nicht aufgebaut werden. | Fehler melden. |
| 403 | `admin_required` | Nur `/admin/…`: der Key hat keine Administratorrechte. | Mit einem Administratorschlüssel anmelden (Dashboard „API-Schlüssel“, oder lokal `ki-basis admin-key --config … --out …`). |
| 403 | `cross_site_request` | Nur `/admin/…`: schreibende Anfrage mit `Sec-Fetch-Site: cross-site`. | Das Dashboard nur direkt (same-origin) verwenden. |

### Gemeinsame Namen (`X-Error-Code`)

| `X-Error-Code` | `code` im Body |
|---|---|
| `unauthorized` | `invalid_api_key`, `key_revoked` |
| `forbidden` | `admin_required`, `cross_site_request` |
| `context_length_exceeded` | `context_too_large` |
| `vision_not_supported` | `model_has_no_vision` |
| `invalid_request` | `invalid_request`, `invalid_user_id`, `invalid_content_type`, `user_mismatch`, `request_too_large`, `model_is_embedding`, `model_not_embedding`, `not_found` |
| `model_unavailable` | `model_unavailable`, `audit_unavailable`, `upstream_unavailable`, `shutting_down`, `insufficient_memory_slot` |
| `upstream_failure` | `invalid_upstream`, `upstream_rejected`, `stream_interrupted`, `internal_error` |
| `timeout` | `timeout_or_cancelled` |
| `client_disconnect` | `client_cancelled` |

Alle übrigen Codes (`model_busy`, `model_loading`, `model_not_found`, …) heißen im Header wie im Body.

### Wiederholen: 429 oder 503?

- **429 `model_busy`**: Das System ist gesund, aber voll. Der Client wartet `Retry-After` Sekunden und wiederholt mit Backoff.
- **503 `model_unavailable`, `shutting_down`, `internal_error`**: Es fehlt Kapazität oder die Zentrale startet neu. `Retry-After` beachten (30 beziehungsweise 10 Sekunden); wiederholt sich der Fehler, ist ein Eingriff nötig.
- **400** und **404** sind nicht wiederholbar, bevor die Anfrage geändert wird.
- Nach `stream_interrupted` ist die Antwort unvollständig; die Wiederholung ist Sache des Clients.

## 2. Fehlercodes der Agenten (`report.error`)

Der Agent meldet feste Kennungen, nie rohen Engine- oder Download-Text. Sie stehen im Server-Report; das Dashboard zeigt sie im Zustand „Aktion fehlgeschlagen“. Die Kennungen sind in `internal/management/types.go` definiert; eine Zentrale ohne diese Codes lehnt den Report ab (siehe [UPGRADE.md](UPGRADE.md)).

| Code | Ursache | Maßnahme des Betreibers |
|---|---|---|
| `download_failed` | Download fehlgeschlagen (Netzwerk, Quelle; nach 4 Versuchen). | Netz zur Modellquelle prüfen und die Aktion wiederholen; ein Teil-Download wird fortgesetzt. |
| `download_stalled` | Seit 2 Minuten kam kein Byte an; der Download wird erneut versucht und endet bei Erfolglosigkeit mit diesem Code. | Bandbreite und Proxy prüfen, wiederholen. |
| `disk_full` | Zu wenig freier Plattenplatz oder das Datenverzeichnis ist nicht beschreibbar. | Platz schaffen (Modellgröße plus Reserve), Verzeichnisrechte prüfen. |
| `local_copy_disk_full` | Zu wenig Platz im Modellordner des Agenten für die Kopie der eigenen GGUF-Datei. | Platz schaffen (Dateigröße plus Reserve) und die Aktion wiederholen. |
| `local_copy_stalled` | Beim Kopieren der eigenen GGUF-Datei kam 2 Minuten lang kein Byte an (z. B. hängendes Netzlaufwerk). | Quelle erreichbar machen und die Aktion wiederholen. |
| `local_copy_failed` | Lesen des Originals oder Schreiben und Aktivieren der Kopie ist fehlgeschlagen (nicht: Platzmangel). | Quelle und Modellordner prüfen, wiederholen. |
| `local_model_unusable` | Die eigene Modelldatei fehlt, ist kein reguläres `.gguf` (auch kein Symlink) oder hat keinen GGUF-Kopf; der Agent meldet bewusst weder Name noch Größe. | Absoluten Pfad einer echten GGUF-Datei angeben. |
| `hash_mismatch` | SHA-256 oder Größe der Datei stimmt nicht mit dem Katalogeintrag überein; die Datei wird nicht aktiviert. Gilt auch für eine eingetragene vorhandene GGUF-Datei. | Datei neu herunterladen beziehungsweise die richtige Datei eintragen. |
| `engine_missing` | `llama-server` wurde nicht gefunden oder ist nicht konfiguriert. Wird nach dem ersten Versuch gemeldet. Mit dem Agentenfenster wird die Laufzeit normalerweise automatisch geladen; der Code bleibt vor allem bei CLI-Betrieb ohne `--engine-binary` und bei einer ungültigen manuellen Laufzeit. | Laufzeit im Agentenfenster importieren oder `--engine-binary` setzen ([BETRIEB.md](BETRIEB.md#laufzeiten-llamacpp)). |
| `runtime_unsupported` | Für Betriebssystem, Architektur und Grafikkarte gibt es keinen festgelegten llama.cpp-Build in der Allowlist. | Laufzeit manuell importieren ([BETRIEB.md](BETRIEB.md#laufzeiten-llamacpp)). |
| `runtime_download_failed` | Download oder Entpacken der Laufzeit ist fehlgeschlagen. | Ausgehendes HTTPS zu `github.com`, `objects.githubusercontent.com` und `release-assets.githubusercontent.com` freigeben, Aktion wiederholen; sonst Laufzeit manuell importieren. |
| `runtime_hash_mismatch` | Die geladene Laufzeit stimmt nicht mit der fest hinterlegten SHA-256 überein; sie wird nicht verwendet. | Wiederholen; bleibt es dabei, Proxy auf veränderte Downloads prüfen und die Laufzeit manuell importieren. |
| `engine_too_old` | `llama-server` hat einen Startparameter abgelehnt. Wird sofort gemeldet, ohne Neustartversuche. | llama.cpp ab Build b8000 oder Version 1.0.0 verwenden. |
| `engine_out_of_memory` | Modell oder Kontext passen nicht in den Speicher (Meldungen wie „out of memory“, „failed to allocate“, `cudaMalloc failed`). Es wird bis zum Limit neu versucht. | Kontext pro Slot oder Slots verringern, kleineres Modell wählen, mehr RAM/VRAM bereitstellen. |
| `model_load_failed` | `llama-server` konnte die Modelldatei nicht laden. Wird sofort gemeldet. | Datei und Engine-Version prüfen; die Architektur muss von der Engine unterstützt werden. |
| `engine_failed` | Die Engine stürzte fünfmal hintereinander aus unbekanntem Grund ab (Wartezeit 1, 2, 4, 8 s; ein Lauf über 10 Minuten setzt den Zähler zurück). | Die Engine-Ausgabe wird nicht gespeichert. Engine manuell mit denselben Parametern starten und die Meldung lesen; Speicher und Treiber prüfen. |
| `external_engine_running` | Einer der Instanz-Ports (Engine-Port plus 0 bis Instanzen minus 1) wird von einem fremden Prozess belegt. | Fremden Prozess beenden oder einen anderen Engine-Port wählen. |
| `hub_models_disabled` | Der Agent lehnt Modelle der offenen Bibliothek ab (Einstellung „Modelle aus der offenen Bibliothek erlauben“ ist aus). | Im lokalen Agentenfenster unter „Erweiterte Einstellungen“ erlauben oder ein Katalogmodell wählen. |
| `invalid_model` | Der Modellauftrag passt nicht zum Katalog oder zum Alias des Knotens. | Katalog von Zentrale und Agent abgleichen (`--catalog`, [README.md](BETRIEB.md#weitere-modelle-modellklassen)). |
| `model_not_downloaded` | Reserviert; der Agent meldet diesen Code derzeit nicht. | – |
| `unknown_error` | Die Zentrale kennt den gemeldeten Fehlercode nicht (neuerer Agent) und ersetzt ihn durch diesen Wert. Der Knoten bleibt nutzbar. | Zentrale auf die Version der Agenten aktualisieren ([UPGRADE.md](UPGRADE.md)). |

Zustand `runtime_downloading` (kein Fehler): Der Agent lädt gerade die Laufzeit; das Dashboard zeigt den Fortschritt. Unbekannte Zustände und Backends eines neueren Agenten werden von der Zentrale toleriert und leer beziehungsweise als unbekannt gemeldet.

Hinweise:

- Bei mehreren Instanzen meldet der Agent den aussagekräftigsten Code; ein spezifischer Code hat Vorrang vor `engine_failed`.
- Die Erkennung beruht auf Textfragmenten der Engine-Ausgabe; nur dafür wird die Ausgabe ausgewertet, gespeichert wird sie nicht. Ändert eine neue Engine-Version ihre Meldungen, erscheint ersatzweise `engine_failed`.

## 3. Verwaltungsfehler (Dashboard, `/admin/…`)

Verwaltungsaktionen liefern `{"error": …}` mit Codes wie `gateway_certificate_host_mismatch`, `node_or_revision_conflict`, `enrollment_not_created`, `catalog_unreachable`, `catalog_access_required`, `outbound_agent_required`, `model_not_in_catalog`, die Bibliothekscodes `hub_ref_invalid`, `hub_not_found`, `hub_no_match`, `hub_ambiguous` (mit Dateiliste), `hub_gated`, `hub_missing_integrity`, `hub_approval_required`, `hub_alias_taken`, `hub_private` (privates oder unbekanntes Repository), `hub_quant_mismatch` (Datei passt nicht zur genannten Quantisierung), `hub_license_unconfirmed` (unbekannte Lizenz nicht bestätigt), `hub_model_in_use` (mit `used_by`) und `hub_model_not_found` beim Entfernen, `hub_models_disabled` (der Server hat Bibliotheksmodelle abgeschaltet), `node_not_ready_or_busy`, `node_test_no_complete_answer` (keine Textantwort; ein Ende durch Ausgabelimit `length` zählt als Erfolg, solange Text ankommt) und `model_hash_conflict`. Die Bereitstellung `POST /admin/models/{modell}/deploy` meldet zusätzlich `device_required` (mehrere Server, `devices` nennt sie; `device` angeben), `no_device` (noch kein Server angemeldet), `no_free_slot` (alle Modellplätze des Servers belegt; ein Modell entfernen), `slot_grant_failed` (der Slot-Auftrag ist fehlgeschlagen und auch die einmalige automatische Wiederholung; im Dashboard wiederholen oder verwerfen). Die Antwort `planned` heißt: ein Plan besteht schon. Ein abgelehnter Autostart erscheint im Status als `error` mit dem Code, bis ein neues deploy ihn löscht sowie `existing_model_required` (lokale Modelle brauchen den Dateipfad `existing_model`). Das Dashboard übersetzt sie in Klartext; die Maßnahme steht in der angezeigten Meldung.

Zusätzlich für Schlüssel und Netzwerk:

| Status | `error` | Ursache | Maßnahme |
|---|---|---|---|
| 409 | `key_managed_by_config` | Der Schlüssel stammt aus der Konfigurationsdatei und ist im Dashboard nicht widerrufbar. | Schlüssel in der Konfiguration entfernen oder einen neuen Schlüssel im Dashboard anlegen. |
| 409 | `last_admin_key` | Der letzte Administratorschlüssel kann nicht widerrufen werden. | Zuerst einen weiteren Administratorschlüssel anlegen. |
| 404 | `key_not_found` | Schlüssel unbekannt oder bereits widerrufen. | Liste aktualisieren. |
| 400 | `invalid_key_request` | Besitzer ungültig (1–128 Zeichen: Buchstaben, Ziffern, `._:-`). | Besitzer korrigieren. |
| 409 | `managed_by_config_file` | Die Netzwerkfreigabe lässt sich nur in der verwalteten Installation per Dashboard ändern; hier steuert die Konfigurationsdatei den Listener. | `listen` in der Konfiguration ändern ([BETRIEB.md](BETRIEB.md#netzwerk-freigeben)). |
| 400 | `invalid_network_settings` | Kein Host angegeben, ungültiger Host oder Port außerhalb 1–65535. | Eingabe korrigieren. |
| 409 | `import_running` | Eine Anwendung hat einen laufenden Import angemeldet; Anhalten oder Neustarten würde ihn stören. | Warten oder im Dashboard bestätigen (`override_import`), siehe [BETRIEB.md](BETRIEB.md#laufende-importe). |
| 409 | `port_in_use` | Der gewählte Port ist belegt. | Anderen Port wählen. |
| 500 | `network_change_failed` | Die Änderung konnte nicht angewendet werden. | Zentrale-Log prüfen; die bisherigen Einstellungen bleiben bestehen. |

Fehler beim Importieren einer Laufzeit im Agentenfenster: `runtime_too_old` (llama.cpp älter als Build b8000), `runtime_archive_invalid`, `runtime_upload_failed`, `runtime_archive_format`, `runtime_archive_too_large`, `runtime_archive_ambiguous`, `runtime_archive_links_not_supported`, `runtime_archive_unresolved_link` und `unsafe_runtime_archive`. Sie bedeuten, dass das gewählte ZIP/TAR.GZ keine einzelne, sichere, ausreichend neue `llama-server`-Laufzeit enthält.
