# Aktualisierung

Anleitung für eine bestehende Installation (Zentrale plus Agenten). Was sich geändert hat, steht im `CHANGELOG.md` im Repository. Der Abschnitt „Von Phase 0 auf Phase 1“ gilt für das Schema v4 (API-Schlüssel und Einstellungen in der Datenbank); die übrigen Abschnitte bleiben für Installationen mit Stand `84cc728` gültig.

## Von Phase 0 auf Phase 1 (Datenbank-Schema v4)

- **Kein Downgrade.** Beim ersten Start legt die neue Zentrale `<Datenbank>.pre-v4.bak` an (im verwalteten Betrieb `gateway.db.pre-v4.bak` im Datenverzeichnis) und migriert dann auf v4. Eine ältere Programmversion kann die v4-Datenbank nicht mehr öffnen. Die `.bak`-Datei ist die Rückfalloption (mit dem alten Programm zurückkopieren); sie enthält Audit und Geräte, also vertraulich aufbewahren.
- **Schlüssel.** In der verwalteten Installation werden die Schlüssel aus `config.json` beim ersten Start in die Datenbank übernommen (Besitzer = Schlüssel-ID); danach gilt die Datenbank, und neue Schlüssel entstehen im Dashboard. Schlüssel aus einer selbst gepflegten Konfigurationsdatei bleiben dort und sind im Dashboard schreibgeschützt.
- **`X-User-ID` ist optional.** Die Identität im Audit (`user_id`) ist jetzt der Besitzer des Schlüssels; ein vom Client gesendeter Header erscheint als `sub_user`. Bestehende Clients mit Header funktionieren unverändert; Auswertungen, die `user_id` als Header-Wert erwartet haben, müssen auf `sub_user` umgestellt werden. Das Anmeldefeld „Benutzer-ID“ im Dashboard darf leer bleiben.
- **Laufzeiten.** Agenten laden `llama-server` jetzt selbst herunter (nur Agentenfenster/Dashboard-Modus). Dafür ausgehend HTTPS zu `github.com`, `objects.githubusercontent.com` und `release-assets.githubusercontent.com` freigeben, sonst `runtime_download_failed`. Eine vorhandene manuelle Laufzeit bleibt unverändert; Linux-GPU-Rechner erhalten den Vulkan-Build, ROCm bleibt ein manueller Import.
- **Dienste.** Wer bisher mit `quickstart` aus einem Arbeitsverzeichnis (`data/local-preview`) lief, übernimmt den Bestand mit `ki-basis service install zentrale --migrate-from data/local-preview` in das Dienstverzeichnis; sonst verlieren angemeldete Agenten ihre CA ([BETRIEB.md](BETRIEB.md#dienste-und-installer)).
- **Netzwerk.** Die Freigabe im Netzwerk wird in der Datenbank gespeichert und hat Vorrang vor `config.json` und `--gateway-port`.
- **Freigabe (Kapazität)** lässt sich im Dashboard ändern; eine neue Anmeldung ist dafür nicht mehr nötig.

## Eigene GGUF-Dateien werden kopiert

Läuft ein Modell aus einem Pfad außerhalb des Agent-Ordners (`existing_model`, „Eigene Datei“), kopiert der Agent die Datei beim nächsten Start einmalig als `<sha>.gguf` in seinen Modellordner; dafür muss Platz in Dateigröße frei sein (sonst `local_copy_disk_full`). Die Kopie wird synchronisiert und geprüft; ein Prüfmarker `<sha>.gguf.ok` hält fest, dass sie vollständig ist. Danach läuft die Engine von der Kopie, das Original wird nicht mehr gelesen und kann gelöscht werden (der Agent zeigt „Kopie geprüft – Original wird nicht mehr benötigt“). Nicht mehr genutzte Modelldateien räumt der Agent selbst auf; das aktuelle und das vorherige Modell jedes Platzes bleiben erhalten. Pfade müssen absolut sein und auf `.gguf` enden. Neben dem Original liegende `mmproj`-Dateien werden nicht mehr geladen (Bilder entfallen für diese Modelle); die Kopie kann sonst nicht mit angenommen werden, weil der Hash nur die Modelldatei abdeckt.

## Zertifikate: ECDSA statt Ed25519

Frühere Versionen stellten CA, Gateway- und Knotenzertifikate mit Ed25519 aus. Windows (Schannel: PowerShell, .NET), macOS und Browser unterstützen das in TLS nicht (`HandshakeFailure`); Linux-/Go-Clients funktionieren weiter. Neue Installationen verwenden ECDSA P-256.

- **Automatische Umstellung ohne neue Anmeldung**: Beim Start der Zentrale ersetzt diese eine Ed25519-CA durch eine neue ECDSA-P-256-CA und stellt das Gateway-Zertifikat neu aus. Die alte CA bleibt als `pki/ca-legacy.crt` zusätzlich vertrauenswürdig, damit Agentenzertifikate der alten CA weiter gelten. Die Zentrale loggt die Umstellung einmal (Deutsch/Englisch).
- **Agenten bleiben verbunden**: Die neue CA ist von der alten quer signiert (Cross-Zertifikat in `pki/gateway.crt`). Angemeldete Agenten, die nur die alte `ca.crt` kennen, prüfen die Kette bis zur alten CA weiter. Bei der nächsten automatischen Zertifikatserneuerung (30 Tage vor Ablauf) erhält der Agent ein Zertifikat der neuen CA und die neue `ca.crt`.
- **Clients (Windows, macOS, Browser)**: einmal die neue `pki/ca.crt` importieren; danach funktioniert die Verbindung.
- **Backups** enthalten `pki/ca-legacy.crt`; ohne diese Datei müssten sich Agenten mit altem Zertifikat neu anmelden. Die Datei kann gelöscht werden, sobald alle Agenten erneuert haben (spätestens 90 Tage nach der Umstellung).

## Reihenfolge

1. **Zentrale vor den Agenten aktualisieren.** Neue Agenten senden Berichte mit zusätzlichen Feldern, Zuständen und Fehlercodes (zuletzt neue Backends und der Zustand `runtime_downloading`). Die aktuelle Zentrale liest Agentenberichte tolerant: Unbekannte Felder werden ignoriert, unbekannte Zustände, Fehlercodes und Backends auf neutrale Werte abgebildet (`unknown_error`). Eine **ältere** Zentrale prüft streng (`DisallowUnknownFields`, feste Fehlercode-Liste) und lehnt solche Heartbeats mit 400 ab; der Knoten würde dann nie bereit. Neue Zentrale mit altem Agent funktioniert immer.
2. Agenten einzeln aktualisieren und neu starten.
3. Clients zuletzt auf die neuen Fehlerbehandlungen und Empfehlungen umstellen.

## Schritt für Schritt

### 1. Sichern

Zentrale beenden oder im Dashboard **Zentrale sichern** wählen und das komplette Datenverzeichnis aufheben: Konfiguration, `pki/` und die Datenbank mit WAL-Dateien. Ein Rückweg ohne diese Sicherung ist nicht vorgesehen. Die Sicherung wächst mit dem Audit-Protokoll; vorher ausreichend freien Platz einplanen. Siehe [BETRIEB.md](BETRIEB.md#sicherung-und-wiederherstellung).

### 2. Zentrale ersetzen

1. Laufende Anfragen auslaufen lassen; beim Beenden (SIGTERM) werden wartende Anfragen mit 503 `shutting_down` beendet und laufende dürfen bis `timeout_seconds` (höchstens 10 Minuten) fertig werden.
2. Programmdatei `ki-basis` (und alle mitgelieferten CLI-Aufrufe, `ki-basis node-list`, `audit-verify` usw.) ersetzen. Zentrale und CLI müssen dieselbe Version haben.
3. Zentrale starten. Die Agenten melden sich innerhalb von 20 Sekunden (Lease) mit ihrer vorhandenen Identität zurück; kein neuer Join.
4. `./ki-basis audit-verify --config config.local.json` ausführen.

Optional: `catalog.local.json` neben der Konfiguration anlegen ([BETRIEB.md](BETRIEB.md#weitere-modelle-modellklassen)). Die Datei darf nicht für Gruppe oder andere beschreibbar sein (`chmod go-w`), sonst bricht der Start ab.

### 3. Konfiguration prüfen

Die neuen Standardwerte gelten nur, wenn der Schlüssel fehlt oder 0 ist. **Ausdrücklich gesetzte Werte bleiben unverändert.** Die Beispieldateien `examples/config.json` und `examples/config-agents.json` enthielten bis zu dieser Version die alten Werte (`timeout_seconds` 180, `max_body_bytes` 1048576, `max_output_tokens` 2048) und sind jetzt auf die neuen Empfehlungen aktualisiert. Installationen, die eine ältere Beispieldatei kopiert haben, laufen weiter mit den alten Grenzen, bis die Werte angepasst werden.

**Zentralen aus der geführten Einrichtung (Dashboard, `quickstart`, `Start-Zentrale.sh`):** Frühere Versionen haben beim ersten Start genau diese alten Werte fest in die `config.json` der Zentrale geschrieben. Ab dieser Version bleiben die drei Felder beim Anlegen leer, sodass die neuen Standardwerte gelten. Bestehende Zentralen behalten ihre Datei; beim Start erscheint dann im Log die Warnung, dass die alten Werte gesetzt sind. Für Claude Code die drei Einträge in der `config.json` der Zentrale anpassen (oder entfernen) und die Zentrale neu starten:

```json
"timeout_seconds": 900,
"max_body_bytes": 8388608,
"max_output_tokens": 32768
```

| Schlüssel | alter Standard | neuer Standard | Empfehlung für Claude Code |
|---|---|---|---|
| `timeout_seconds` | 180 | 900 | 900 oder mehr; auf CPU höher (Maximum 3600) |
| `max_body_bytes` | 1 MiB | 8 MiB | 8388608 (Maximum 16777216) |
| `max_output_tokens` | 2048 | 32768 | 32768 (Maximum 131072) |
| `queue_max` | – | 256 | nach Bedarf |
| `queue_max_per_key` | – | `min(queue_max, max(4, queue_max/2))` | bei vielen Nutzern hinter einem Key erhöhen |
| `queue_wait_seconds` | – | `min(120, timeout_seconds)` | darf `timeout_seconds` nicht überschreiten |

Eine Konfiguration mit `timeout_seconds` unter 120 lädt weiter; die Wartezeit wird dann auf `timeout_seconds` begrenzt. Die Konfiguration darf keine unbekannten Schlüssel enthalten.

### 4. Agenten aktualisieren

Je Agent: Programm ersetzen, `llama-server` auf die Mindestversion bringen (siehe unten), Agent neu starten. Ein vorhandener Modellauftrag wird nach dem Start wiederhergestellt. **Im Dashboard-Modus** wählt der Agent beim nächsten Start das automatische Profil statt der früheren festen 2048 Token Gesamtkontext; Slots und Kontext danach in der Serveransicht prüfen ([BETRIEB.md](BETRIEB.md#automatische-profile)).

Eine Obergrenze beachten: Slots über der **Freigabe** werden gekappt. Ein früher mit Kapazität 1 angemeldeter Server nutzt auch auf großer GPU nur einen Slot. Eine höhere Freigabe stellen Sie im Dashboard ein (Kapazität speichern, siehe [BETRIEB.md](BETRIEB.md#kapazität-ändern)); Stände vor Phase 1 erforderten dafür eine neue Anmeldung.

### 5. Verifizieren

1. `GET /v1/models` und eine Testanfrage je Modell.
2. Dashboard: alle Knoten „Bereit“, Slots × Kontext plausibel, Engine-Version angezeigt.
3. Probe mit zwei gleichzeitigen Anfragen auf einem Slot: die zweite wartet und wird bedient, sie erhält kein 503.
4. Optional: `python scripts/agent_smoke.py …` (`docs/dev/VALIDATION.md` im Repository).

## `--context-size` gilt jetzt pro Slot

Betroffen ist der direkte Kommandozeilenbetrieb `ki-basis agent run --engine-binary … --model-file … --context-size N`. Der Standardwert ist 4096; erlaubt sind 512 bis 131072.

| | Alt | Neu |
|---|---|---|
| Bedeutung von `--context-size` | Gesamtkontext der Engine, geteilt durch die Slots | Kontext **pro Slot** |
| Engine-Parameter | `--ctx-size N --parallel <Kapazität>` | `--ctx-size Slots×N --parallel <Slots> --kv-unified` |

**Beispiel.** Ein Knoten wurde mit `--capacity 4` angemeldet und mit `--context-size 8192` gestartet.

- Alt: Gesamtkontext 8192, auf vier Slots verteilt, also 2048 Token je Anfrage.
- Neu mit unverändertem Befehl: 4 Slots × 8192 = Gesamtkontext 32768, also 8192 Token je Slot. Der KV-Cache ist viermal so groß. Reicht der Speicher nicht, meldet der Agent `engine_out_of_memory`.

Maßnahmen:

- Gleiches Speicherverhalten wie früher: `--context-size 2048` (8192 geteilt durch 4).
- Claude Code: mindestens `--context-size 32768`. Bei 4 Slots sind das 131072 Token Gesamtkontext; Speicherbedarf vorher mit [BETRIEB.md](BETRIEB.md#kontext-pro-slot-und-speicher) abschätzen. Mit `--kv-unified` teilen sich die Slots den Pool; ein einzelner Slot darf bei freiem Pool mehr als den garantierten Wert nutzen. Gemeldet wird immer der garantierte Wert.
- Zu wenig Speicher: Kapazität (Freigabe) verkleinern oder Kontext pro Slot verringern.

## llama.cpp-Mindestversion

Erforderlich ist llama.cpp **ab Build b8000** (oder Version 1.0.0 und neuer). Der Agent startet die Engine mit `--fit`, `-fa on`, `--kv-unified`, `--jinja`, `--metrics` und gegebenenfalls `--n-cpu-moe`; `/v1/messages` setzt eine neuere Engine voraus. Prüfen mit `llama-server --version`.

- Der Import eines Laufzeitarchivs lehnt ältere Versionen mit `runtime_too_old` ab. Nicht erkennbare Versionen (eigene Builds) werden mit einer Warnung zugelassen; lehnt die Engine dann einen Parameter ab, meldet der Agent `engine_too_old`.
- Die Revision der Modelle ändern, wenn sich die Engine-Version ändert und Sie die Revision daran gebunden haben. Alle Knoten eines Modellalias brauchen dieselbe Revision (Mischbetrieb zweier Engine-Versionen unter einer Revision vermeiden).

## Verhalten für Clients

- **Warten statt Fehler**: Ausgelastete Slots führen nicht mehr zu 503. Die Anfrage wartet bis `queue_wait_seconds` (Standard höchstens 120 s). Client-Timeouts müssen größer sein als die Wartezeit plus Antwortzeit.
- **429 `model_busy`** (`Retry-After: 5`): Warteschlange voll, Key-Limit erreicht oder Wartezeit abgelaufen. Mit Backoff wiederholen.
- **503 `model_unavailable`** (`Retry-After: 30`) und **503 `shutting_down`** (`Retry-After: 10`): kein bereiter Knoten beziehungsweise Neustart. Mit dem angegebenen Abstand wiederholen.
- **400 `context_too_large`**: nicht wiederholen; Anfrage verkürzen.
- **499 `client_cancelled`** erscheint nur im Audit.
- Clients, die bisher auf 503 `model_busy` reagiert haben, müssen 429 behandeln. Die vollständige Liste steht in [FEHLERCODES.md](FEHLERCODES.md).
- Batch-Werkzeuge sollten `X-Priority: background` senden, damit sie interaktive Nutzer nicht verdrängen.

## Rückweg

1. Zentrale und Agenten beenden.
2. Die alte Programmdatei zurückkopieren. Ab Schema v4 kann die ältere Version die Datenbank nicht mehr öffnen: das gesicherte Datenverzeichnis aus Schritt 1 (oder `<Datenbank>.pre-v4.bak` als `gateway.db`) wiederherstellen. Ein Rückweg ohne diese Sicherung ist nicht möglich.
3. Konfiguration zurückschreiben. Schlüssel, die nur die neue Version kennt (`queue_max`, `queue_max_per_key`, `queue_wait_seconds`), müssen entfernt werden, weil die alte Version unbekannte Schlüssel ablehnt.
4. Agenten und Zentrale müssen gemeinsam auf den alten Stand zurück: Eine alte Zentrale lehnt Berichte neuer Agenten ab, ein neuer Agent wird daher an einer alten Zentrale nie bereit.

