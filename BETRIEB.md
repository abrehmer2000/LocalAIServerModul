# Betriebshandbuch

Für Betreiber: von der Installation über Schlüssel, Netzwerk und Server bis zu Überwachung, Sicherung und Aktualisierung. Der Normalweg läuft vollständig im Dashboard; Kommandozeilen-Alternativen stehen im [Anhang „Ohne GUI“](#anhang-ohne-gui). Kurzer Einstieg: [README.md](README.md). Begriffe: [GLOSSAR.md](GLOSSAR.md). Fehlercodes: [FEHLERCODES.md](FEHLERCODES.md).

## Dienste und Installer

Die Pakete installieren zwei Dienste: die **Zentrale** (Dashboard und API) und den **Agent** (Modellserver, Agentenfenster auf `127.0.0.1:3100`).

| System | Paket | Datenverzeichnis der Zentrale | Verhalten nach der Installation |
|---|---|---|---|
| Windows | MSI | `C:\ProgramData\KI-Basis\Zentrale` | Zentrale läuft als Dienst, Agent-Dienst installiert, aber nicht gestartet; Firewall-Ausnahme für TCP 8443; Startmenü „KI-Basis öffnen“ und „KI-Basis Server hinzufügen“ |
| macOS | `.pkg` (universal) | `/Library/Application Support/KI-Basis/Zentrale` | Zentrale läuft als Dienst (Konto `_kibasis`); Agent bleibt gestoppt |
| Linux | `.deb`, `.rpm`, `.tar.gz` | `/var/lib/ki-basis/zentrale` | Dienste `ki-basis-zentrale` und `ki-basis-agent` installiert, nicht gestartet: `systemctl enable --now ki-basis-zentrale` |

**Bekannte Lücke (macOS):** Es gibt dort keinen Menüeintrag, der das Agentenfenster öffnet; der Agent-Dienst bleibt gestoppt, bis er mit `sudo ki-basis service install agent` eingerichtet wird. Das ist ein Terminalschritt und wurde nicht auf echter Hardware geprüft. Auf Linux mit Desktop gibt es den Eintrag „KI-Basis Server hinzufügen“ (`ki-basis agent-ui`).

**Autostart bei „Diesen Rechner verwenden“:** Unter Windows startet das Dashboard den installierten Dienst „KI-Basis-Agent“ (Datenordner `C:\ProgramData\KI-Basis\Agent`). Der Dienst steht seit der Installation fest auf automatischem Start (verzögert); „Autostart aus“ legt nur die Datei `autostart.off` im Datenordner an, worauf sich der Agent beim Dienststart durch den Rechnerstart sofort sauber beendet (Exit 0); gezielte Starts („Diesen Rechner verwenden“, „Starten“) übergeben `on-demand` und laufen trotzdem; ohne diesen Dienst wird kein Autostart gemeldet. Unter Linux ohne Paket wird eine systemd-Benutzereinheit samt `loginctl enable-linger` angelegt; scheitert das, läuft der Agent nur bis zum nächsten Neustart. Unter macOS gibt es ohne Dienst keinen Autostart. In diesen Fällen zeigt das Dashboard „startet nach einem Neustart nicht automatisch“: dann `ki-basis service install agent` (siehe unten) ausführen.

Das Datenverzeichnis des Agents heißt entsprechend `Agent` beziehungsweise `agent`. Es enthält die Identität des Knotens, Einstellungen und heruntergeladene Laufzeiten. Die Zugangsdatei `access.json` mit dem ersten Administratorschlüssel liegt im Datenverzeichnis der Zentrale und ist nur für den Dienstbenutzer und Administratoren lesbar.

**Befehle** (Administratorrechte nötig; die Pakete rufen sie selbst auf):

- `ki-basis service install zentrale|agent [--dir D] [--api-port 8443] [--port 3000] [--no-start] [--migrate-from D]` und `ki-basis service uninstall zentrale|agent`. `service run` ist der Einstieg des Dienstmanagers, nicht für Handbetrieb gedacht.
- `ki-basis open [--dir D] [--print]` öffnet das Dashboard im Browser (Standard `http://127.0.0.1:3000`; ein anderer Port steht in der Datenbank). Der Schlüssel wird nur eingetragen, wenn Ihr Benutzer die Zugangsdatei lesen darf; sonst erscheint die Anmeldeseite.
- Bestand aus `quickstart` (`data/local-preview`) übernehmen: `ki-basis service install zentrale --migrate-from data/local-preview`. Das kopiert Konfiguration, Datenbank und `pki/` in das Dienstverzeichnis; ohne diese Übernahme verlieren angemeldete Agenten ihre CA.

**Signierung.** Die Release-Pipeline (`.github/workflows/release.yml`) baut die Pakete immer, signiert sie aber nur, wenn die Geheimnisse im Repository hinterlegt sind; sonst steht `-unsigned` im Dateinamen. Der Eigentümer des Repositories muss dafür setzen:

| Plattform | Geheimnisse |
|---|---|
| Windows | `WINDOWS_SIGN_CERT` (Base64-PFX), `WINDOWS_SIGN_PASSWORD` |
| macOS | `APPLE_DEVELOPER_ID`, `APPLE_INSTALLER_ID`, `APPLE_CERT_P12`, `APPLE_CERT_PASSWORD`, `APPLE_ID`, `APPLE_TEAM_ID`, `APPLE_NOTARY_PASSWORD` (Signierung und Notarisierung) |
| Linux und Prüfsummen | `GPG_KEY` (signiert `SHA256SUMS`) |

Unsignierte Pakete sind für Pilotbetrieb geeignet; Windows SmartScreen und macOS Gatekeeper warnen davor. Keine globale Sicherheitseinstellung deaktivieren, sondern die einzelne Installation bewusst freigeben.

## API-Schlüssel und Identität

Schlüssel werden im Dashboard unter **API-Schlüssel** verwaltet und in der Datenbank gespeichert (nur als SHA-256-Hash; der Klartext erscheint genau einmal bei der Erstellung).

- **Besitzer.** Beim Erstellen wird ein Besitzer vergeben (z. B. `team-a`; 1–128 Zeichen: Buchstaben, Ziffern, `._:-`). Die Identität einer Anfrage ist der Besitzer des Schlüssels: Das Audit trägt ihn als `user_id`. Verwaltungsaktionen stehen als `admin:<Besitzer>` im Audit.
- **Unter-Benutzer.** `X-User-ID` ist optional. Setzt eine Anwendung ihn (ein Wert, gleiches Format), steht er im Audit als `sub_user`; die faire Warteschlange verteilt dann je Unter-Benutzer. Er ist keine geprüfte Identität: Die Anwendung muss ihn aus ihrer eigenen Anmeldung ableiten. Ein leerer Header gilt als nicht gesetzt. Das Anmeldefeld „Benutzer-ID“ im Dashboard ist ebenfalls optional.
- **Administratorschlüssel** dürfen die Verwaltung (`/admin/…`) nutzen, Anwendungsschlüssel nicht (403 `admin_required`). Der letzte Administratorschlüssel kann nicht widerrufen werden (`last_admin_key`).
- **Widerruf** wirkt sofort für neue Anfragen; wartende Anfragen des Schlüssels enden sofort mit 401 `key_revoked`, laufende Antworten dürfen zu Ende laufen (sie halten bereits einen Platz und enthalten nur Daten, die der Schlüssel schon abrufen durfte). Schlüssel aus einer Konfigurationsdatei (`keys` in `config.json`) sind schreibgeschützt und im Dashboard nicht widerrufbar (`key_managed_by_config`).
- **Verwaltete Installation.** Beim ersten Start mit leerer Schlüsseltabelle werden die Schlüssel aus `config.json` in die Datenbank übernommen (Besitzer = Schlüssel-ID, Audit `admin.key_imported`); ab dann gilt die Datenbank. Dadurch lässt sich auch der erste Administratorschlüssel im Dashboard ersetzen.
- Empfehlung: ein Schlüssel pro Anwendung oder Team, Besitzer sprechend wählen; ein Schlüssel pro Open-WebUI-Instanz (`docs/open-webui.md` im Repository).

## Netzwerk freigeben

Standardmäßig bindet die Zentrale an `127.0.0.1`. Im Dashboard den Bereich **Im Netzwerk freigeben** öffnen, die Hosts eintragen (IP-Adressen oder Namen, unter denen Clients und Agenten die Zentrale erreichen; mindestens einer, höchstens 16) und gegebenenfalls den Port ändern. Beim Übernehmen stellt die Zentrale ein neues Gateway-Zertifikat für diese Hosts aus, bindet auf `0.0.0.0:<Port>` und speichert die Auswahl in der Datenbank (Einstellung `network`, Audit `admin.settings_changed`), nicht in `config.json`. Dahinter steht `POST /admin/settings/network` (`{"exposed":true,"port":8443,"hosts":["…"]}`); `GET /admin/settings/network` liefert den Stand samt CA (`ca_pem`).

- **Firewall.** Den Port (Standard 8443) in der Firewall des Rechners selbst öffnen. Das macht die Zentrale nicht; nur das Windows-Paket legt eine Ausnahme für 8443 an. Das Dashboard selbst bleibt auf Loopback.
- **CA verteilen.** Clients und Agenten müssen der Installations-CA vertrauen: im Bereich „Im Netzwerk freigeben“ **CA-Zertifikat herunterladen** und auf den Clients einspielen (Claude Code: `NODE_EXTRA_CA_CERTS`). Die Datei ist öffentlich; der private CA-Schlüssel (`pki/ca.key`) verlässt die Zentrale nie.
- **Rangfolge der Listener-Adresse:** gespeicherte Einstellung vor `config.json` vor dem Startparameter `--gateway-port`.
- **Fehler.** `port_in_use`, `invalid_network_settings`, `managed_by_config_file` (Installation mit eigener Konfigurationsdatei: den Listener dort ändern, siehe Anhang); Details in [FEHLERCODES.md](FEHLERCODES.md).
- Nach Wiederherstellung auf einem anderen Rechner prüft die Zentrale gespeicherte Hosts erneut; Hosts, die auf keiner Netzwerkschnittstelle mehr vorkommen, werden verworfen (Loopback bleibt).
- Ein vorgeschalteter Proxy muss TLS bis zur Zentrale durchreichen (Geräte-mTLS der Agenten).

## Server hinzufügen und Modelle

**Gleicher Rechner:** „Diesen Rechner verwenden“ meldet den lokalen Agenten ohne Verbindungsdatei an; ist er nicht gestartet, bietet das Dashboard „Agent auf diesem Rechner starten“ an. Eine eigene GGUF-Datei muss der Betreiber mit ihrem SHA-256 freigeben.

**Embeddings:** Der Katalogeintrag „Eigene Embedding-GGUF-Datei“ (Alias `local-embedding-gguf`) startet die Engine mit `--embeddings`; trägt die Datei keinen Pooling-Typ, ergänzt der Agent `--pooling mean`. Ein Server bedient entweder Chat oder Embeddings; für beides sind zwei Server nötig, auf einem Rechner als Begleitknoten per Klick („Embedding-Modell hinzufügen“ auf der Serverkarte; „Embedding-Modell entfernen“ dort sperrt den Zugang zugleich; im Agentenfenster danach den Zugang in der Zentrale sperren). Aufruf: `POST /v1/embeddings` mit `model` und `input`.

1. **Dashboard → Server hinzufügen.** Name vergeben und die HTTPS-Adresse der Zentrale eintragen, die der neue Rechner erreichen kann (nicht `127.0.0.1`, es sei denn, es ist derselbe Rechner). Das Feld „Gleichzeitige Anfragen auf diesem Server“ ist die **Freigabe**, die Obergrenze der Slots (siehe [Kapazität ändern](#kapazität-ändern)). Replikate eines vorhandenen Modells übernehmen Alias und Revision.
2. **Verbindungsdatei** herunterladen (einmal verwendbar, zehn Minuten gültig; erneuerbar).
3. Auf dem Modellserver das **Agentenfenster** öffnen (Startmenü „KI-Basis Server hinzufügen“, der Agent-Dienst unter `http://127.0.0.1:3100`, oder `ki-basis agent-ui`) und die Datei importieren. Das Fenster prüft vorab Plattform, freien Port, Speicherpfad und die HTTPS-Erreichbarkeit der Zentrale mit der CA, bevor der Code verbraucht wird.
4. **Dashboard → Server → Modell wählen → „Herunterladen und starten“.** Der Agent lädt die Laufzeit (falls nötig, siehe [Laufzeiten](#laufzeiten-llamacpp)) und das Modell, prüft die SHA-256-Summe und startet die Engine. Teil-Downloads sind fortsetzbar; freier Plattenplatz wird vorher geprüft. Der Modellauftrag bleibt gespeichert, wenn der Agent kurz offline ist.
5. **Test.** „Testen“ reserviert genau diesen Server und verlangt eine vollständige Antwort; ein gestarteter Prozess allein gilt nicht als Erfolg.

Der Agent im Modus „ausgehend“ (Standard der Dashboard-Anmeldung) braucht nur ausgehendes HTTPS zur Zentrale und keinen offenen Port. Auf einem entfernten Linux-Server ohne Desktop kann das Agentenfenster den Server über SSH einrichten („Anderen Linux-Server über SSH einrichten“); die Schritte führt das Fenster selbst. Das Agentenfenster ist nur auf `127.0.0.1` erreichbar; seine Aktionen brauchen den zufälligen Sitzungsschlüssel aus dem Startlink. Einen Server **sperren** Sie im Dashboard; das wirkt bei der nächsten Zuweisung.

## Laufzeiten (llama.cpp)

Der Agent lädt die Inferenz-Laufzeit `llama-server` selbst herunter, wenn ein Modell gestartet wird und keine passende Laufzeit vorhanden ist (`internal/runtimes`). Der Download ist auf eine fest eingebaute Liste beschränkt (aktuell llama.cpp **b12900**, mit fester SHA-256 je Archiv; ein abweichender Hash führt zu `runtime_hash_mismatch`). Die Laufzeiten liegen im Datenverzeichnis des Agents unter `runtimes/`; die aktive und eine vorherige Version bleiben erhalten.

| System | Hardware | Build |
|---|---|---|
| Windows x64 | NVIDIA | CUDA (Rückfall Vulkan, CPU) |
| Windows x64 | AMD und andere GPUs | Vulkan (Rückfall CPU) |
| Windows x64 | ohne GPU | CPU |
| Linux x64 | NVIDIA, AMD und andere GPUs | **Vulkan**: llama.cpp liefert für Linux keine fertigen CUDA- oder ROCm-Archive |
| Linux x64 und arm64 | ohne GPU (arm64 immer) | CPU |
| macOS Apple Silicon | – | Metal |
| macOS Intel | – | CPU |

- **ROCm** (und alles, was die Liste nicht abdeckt, `runtime_unsupported`) geht nur per **manuellem Import** eines selbst gewählten Laufzeitarchivs im Agentenfenster (ZIP oder TAR.GZ; der Import startet die Laufzeit mit `--version` und lehnt Archive älter als Build b8000 mit `runtime_too_old` ab).
- Eine **manuell importierte oder konfigurierte** Laufzeit wird nie automatisch ersetzt.
- Der Direktbetrieb `agent run` lädt nichts herunter; dort `--engine-binary` setzen oder eine laufende Engine verwenden (Anhang).
- GPU-Treiber installiert KI-Basis nicht.
- **Firewall für ausgehende Downloads.** Der Agent braucht HTTPS zu `github.com`, `objects.githubusercontent.com` und `release-assets.githubusercontent.com` (Laufzeit) sowie zu Hugging Face (Modelle). Weiterleitungen werden auf diese Hosts begrenzt.
- Während des Ladens zeigt das Dashboard den Zustand `runtime_downloading` mit Fortschritt.

## Von einer CPU zu vielen GPUs

### Stufe 1: ein CPU-Server

Zentrale und erster Agent laufen auf demselben Rechner: Paket installieren, Dashboard öffnen, **Server hinzufügen** (Adresse der Zentrale `https://127.0.0.1:8443`, Loopback ausdrücklich bestätigen), Verbindungsdatei im Agentenfenster importieren und ein Modell mit Ausführung **CPU** starten. Für reine CPU eignen sich die kleinen Katalogeinträge (`gemma-4-e2b`, `gemma-4-e4b`); die Mindestanforderungen zeigt das Dashboard.

Der automatische Plan wählt auf CPU `physische Kerne / 4` Slots (mindestens 1, höchstens 4) mit 16384 Token Kontext pro Slot (weniger bei knappem RAM, siehe [Automatische Profile](#automatische-profile)). Hinweise:

- Der erste Claude-Code-Aufruf kann auf CPU **mehrere Minuten** dauern, weil der große System-Prompt verarbeitet werden muss. `timeout_seconds` (Standard 900) muss dafür reichen; auf CPU höher setzen.
- Die **Freigabe** (Feld „Gleichzeitige Anfragen auf diesem Server“, Standard 1) begrenzt die Slots. Sie lässt sich später ändern ([Kapazität ändern](#kapazität-ändern)).

### Stufe 2: weitere CPU-Agenten

Jeder weitere Rechner bekommt über **Server hinzufügen** eine eigene Verbindungsdatei. Wichtig:

- **Gleicher Modellalias und gleiche Revision** wie der erste Knoten; das Dashboard übernimmt beides bei Replikaten. Eine abweichende Revision wird abgelehnt (`node_or_revision_conflict`).
- Jeder Knoten braucht eine eindeutige Knoten-ID.
- Die Zentrale verteilt Anfragen nach Last, gemessenem Tempo und Unterhaltungs-Affinität. Eine Unterhaltung bleibt nach Möglichkeit auf einem Knoten, damit der Prompt-Cache wirkt.
- Agenten im Modus „ausgehend“ brauchen keinen eingehenden Port; sie müssen nur die Zentrale per HTTPS erreichen. Die Zentrale muss vom Agent aus erreichbar sein und ihr Zertifikat muss die verwendete Adresse enthalten (Hosts unter [Netzwerk freigeben](#netzwerk-freigeben); ohne GUI `init-tls --host`).

### Stufe 3: ein GPU-Agent

Neuer Agent mit GPU: Der GPU-Treiber muss installiert sein; die Anwendung installiert keine Treiber. Die passende `llama-server`-Laufzeit lädt der Agent selbst (unter Linux ist das der Vulkan-Build; ROCm nur per Import, siehe [Laufzeiten](#laufzeiten-llamacpp)). Erkannt werden NVIDIA über `nvidia-smi`, AMD über `rocm-smi` und Apple Silicon (Metal, 70 % des RAM als nutzbarer Speicher).

- **Linux mit NVIDIA:** Der Prüfschritt der Einrichtung meldet, was für Vulkan fehlt: den Loader (`libvulkan1` auf Debian/Ubuntu, `vulkan-loader` auf Fedora) oder den NVIDIA-ICD `nvidia_icd.json` (proprietärer Treiber mit Vulkan-Teil). Ohne diese Teile läuft das Modell auf der CPU. Ob die GPU wirklich beschleunigt, prüfen Sie mit `validation/gpu/run.sh` und der Checkliste in `validation/gpu/README.md` (Tokens pro Sekunde CPU gegen GPU); das lässt sich nur auf echter Hardware messen.
- **Freigabe beim Anmelden ausreichend hoch setzen**, z. B. 8 oder 16. Der Agent meldet seine Slots aus VRAM und Modell; die Zentrale kappt sie auf die Freigabe. Eine Freigabe von 1 nutzt auch eine große GPU nur mit einem Slot. Nachträglich lässt sie sich im Dashboard ändern ([Kapazität ändern](#kapazität-ändern)).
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
| Freigabe | Administrator beim Anmelden oder später im Dashboard (`--capacity`, 1 bis 128) | Obergrenze |
| Slots | Agent (automatisch oder Überschreibung im Dashboard; 1 bis 64) | tatsächlich gestartete parallele Plätze |
| Kapazität | Zentrale: `min(gemeldete Slots, Freigabe)` | Zahl gleichzeitig vergebener Anfragen |

Bei statischen Knoten gilt der Konfigurationswert `capacity`; die Zentrale kennt dort den Kontext nicht und kann nicht nach Kontext routen. Jeder Wechsel der Kapazität steht im Audit als `node.capacity_changed`.

**Gleiche Revision je Alias**: Alle Knoten eines Alias, auch gemischte CPU- und GPU-Knoten, tragen dieselbe `revision`. Ändern Sie Modell, Quantisierung oder Engine-Version, vergeben Sie eine neue Revision und stellen Sie alle Knoten um. Der Wechsel ist nicht schrittweise möglich, weil die Zentrale eine abweichende Revision ablehnt; für eine Umstellung ohne Ausfall einen neuen Alias verwenden.

### Kapazität ändern

Die Freigabe eines angemeldeten Servers lässt sich im Dashboard ändern: in der Serverkarte das Feld **Kapazität (Slots)** (ganze Zahl 1 bis 128) setzen und **Kapazität speichern**. Dahinter steht `POST /admin/nodes/{id}/capacity` (`{"capacity": N}`). Die Zentrale wendet den Wert sofort an, der Agent erhält ihn mit dem nächsten Heartbeat (Sekunden); die Änderung steht im Audit (`node.capacity_changed`). Ein neuer Knoten mit neuer ID ist dafür nicht mehr nötig. Die tatsächlichen Slots bestimmt weiterhin der Agent aus Hardware und Modell; die Freigabe ist nur die Obergrenze.

### Laufende Importe

Anwendungen können einen Import anmelden (`/v1/import-leases`). Solange eine Reservierung besteht, lehnt die Zentrale „Anhalten“ und „Starten“ (Neustart mit anderen Werten) eines laufenden Modells mit 409 `import_running` ab; das Dashboard fragt nach und führt die Aktion nach Bestätigung trotzdem aus. Download, erster Start, Widerruf und das Entladen eines Modells „bei Bedarf“ sind nicht betroffen.

Eine abgelaufene Reservierung zählt weiter, bis sie beendet wird: Verliert die Anwendung kurz die Verbindung, soll das Modell nicht mitten im Import neu starten. Nach einem abgestürzten Import die Aktion im Dashboard bestätigen oder die Reservierung entfernen: `GET /admin/import-leases` listet sie, `DELETE /admin/import-leases/{id}` entfernt eine. Die Reservierung gilt für alle Modelle, weil die Anwendung keines nennt. Audit: `import.lease_created`, `import.lease_released` (Verlängerungen nicht).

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

Dieselben Daten liefert `GET /v1/status` (mit Key; je Knoten `id`, `model`, `capacity`, `active`, `state`, `ctx_per_slot`, `queued`, `tokens_per_second`, `consecutive_failures`). `queued` ist je Modell identisch und darf nicht über Knoten summiert werden. `/healthz` zeigt nur, dass der HTTP-Prozess läuft.

### Audit

Wichtige Ereignisse: `gateway.started`, `inference.accepted`, `inference.completed`, `inference.failed`, `request.rejected` (Ergebnis zeigt den Code, z. B. `model_busy`), `auth.rejected_summary` (Anfragen ohne gültigen Schlüssel, gesammelt pro Minute), `node.joined`, `node.readiness_changed`, `node.lease_expired`, `node.capacity_changed`, `node.revoked`, `node.certificate_renewed`, `model.state_changed`, `admin.key_created`, `admin.key_revoked`, `admin.key_imported`, `admin.settings_changed`. Der Eintrag einer Anfrage enthält `user_id` (Besitzer des Schlüssels) und, falls der Client `X-User-ID` gesendet hat, `sub_user`. Der Eintrag `inference.accepted` nennt zusätzlich `model_commit` und `model_sha256` der geladenen Datei; bei eigenen GGUF-Dateien ist `model_commit` `local-<sha12>` (die ersten 12 Hex-Zeichen des SHA-256). Prüfen und exportieren (bei verwalteter Installation liegt die Konfiguration als `config.json` im Datenverzeichnis):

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
| Ollama-Zugang ohne TLS (optional, standardmäßig aus) | 11434 (HTTP) | eingehend, nur für die eingetragenen Client-Netze öffnen |
| Dashboard lokal | 3000 (Dienst, `quickstart`, `web-preview`) | Loopback |
| Agentenfenster | 3100 | Loopback |
| Modell-Download | ausgehend HTTPS zu Hugging Face | vom Agent |
| Laufzeit-Download | ausgehend HTTPS zu `github.com`, `objects.githubusercontent.com`, `release-assets.githubusercontent.com` | vom Agent |

Ein Listener außerhalb von Loopback erfordert TLS; die verwaltete Installation stellt das Zertifikat selbst aus, bei eigener Konfiguration sind `tls_cert` und `tls_key` nötig, sonst startet die Zentrale nicht. Ein vorgeschalteter Proxy muss TLS bis zur Zentrale durchreichen, weil die Agenten per Geräte-mTLS arbeiten.

### Sicherung

Die Zentrale hält ihren Zustand im Datenverzeichnis: Konfiguration, `pki/`, die SQLite-Datenbank (mit WAL-Dateien) und optional `catalog.local.json`. Sicherung über das Dashboard (**Zentrale sichern**, enthält Konfiguration, PKI und eine konsistente Datenbank, nur für Administratoren) oder bei beendeter Zentrale als Kopie des gesamten Verzeichnisses. Agenten sichern ihre Identität (`agent.json`, enthält den privaten Geräteschlüssel) separat; eine Identität darf nie auf zwei Rechnern gleichzeitig laufen. Modelldateien werden nicht gesichert; sie lassen sich neu laden. Archive enthalten Geheimnisse und sind unverschlüsselt. Wiederherstellung: [Sicherung und Wiederherstellung](#sicherung-und-wiederherstellung).

## Last und Warteschlange im Betrieb

Anfragen ohne freien Slot warten fair je Modell (reihum über Schlüssel, dann über Unter-Benutzer; FIFO je Gruppe). Konfiguration: `queue_max` (Standard 256), `queue_max_per_key` (Standard `min(queue_max, max(4, queue_max/2))`), `queue_wait_seconds` (Standard `min(120, timeout_seconds)`). Fällt das letzte bereite Replikat eines Modells aus, erhalten wartende Anfragen sofort 503. Die Engine startet mit `--cache-reuse 256`: Übereinstimmende Blöcke des Prompt-Caches (ab 256 Token) werden auch dann wiederverwendet, wenn sich der Prompt davor verschoben hat.

- Zu viele 429: Slots oder Knoten ergänzen; `queue_max_per_key` erhöhen, wenn viele Nutzer denselben Key teilen; `queue_wait_seconds` verlängern, wenn Clients länger warten dürfen (höchstens `timeout_seconds`).
- Batch-Werkzeuge mit `X-Priority: background` senden lassen ([README.md](README.md#claude-code-verbinden)).
- Ein Knoten mit wenig Kontext bedient nur kurze Prompts; lange Prompts warten dann auf passende Knoten.
- Widerruf (`node-revoke` oder Dashboard) wirkt bei der nächsten Zuweisung, auch wenn er per CLI von außen erfolgt. Laufende Antworten dürfen zu Ende laufen.

## Monitoring (/admin/metrics)

`GET /admin/metrics` liefert Prometheus-Text (`text/plain; version=0.0.4`). Zugriff nur mit Admin-Key (`Authorization: Bearer ...`); `X-User-ID` ist nicht nötig. Die Zähler liegen im Speicher und beginnen nach einem Neustart bei 0. Es gibt keine Nutzer-IDs, Key-IDs oder Inhalte; `model` stammt aus der Konfiguration (sonst `other`).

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

## Weitere Modelle (Modellklassen)

Der Downloadkatalog ist eine feste Allowlist. Eingebaut ist die Gemma-4-Familie aus Googles offiziellen QAT-Q4_0-GGUF-Repositories: `gemma-4-e2b`, `gemma-4-e4b`, `gemma-4-12b`, `gemma-4-26b-a4b` (Klasse `standard`) und `gemma-4-31b` (Klasse `gross`). Der Alias `gemma-4-26b-a4b` ist das gewünschte Standardprofil; ein hinterlegtes Profil bedeutet keine erfolgte Installation und ersetzt keinen Hardwaretest. Weitere Modelle trägt der Betreiber in `catalog.local.json` ein (neben `config.json` der Zentrale und neben dem Agent-Zustand; eine fehlende Datei ist in Ordnung, eine ungültige bricht den Start ab). Die Datei darf nicht für Gruppe oder andere beschreibbar sein.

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

- Der Betreiber prüft Lizenz und Quelle selbst; KI-Basis verifiziert sie nicht. Heruntergeladen wird nur, was auf einen festen Commit und eine SHA-256 aufgelöst werden kann. Optional kann ein Eintrag `commit` (40 Hex-Zeichen) und `sha256` (64 Hex-Zeichen) festschreiben; abweichende Werte brechen den Download ab.
- `recommended_ctx_per_slot`: 0 oder weggelassen heißt keine Empfehlung, sonst 512 bis 131072.
- Ungültige Einträge (Repository ohne `owner/name`, Dateiname mit Pfadtrennern oder ohne `.gguf`, doppelter Alias, unbekannte Klasse, fehlende Lizenz) lassen den Start mit Fehler abbrechen.
- Das Dashboard zeigt den Katalog nach Klasse (Standard / Groß) mit Mindestanforderungen und warnt, wenn ein Server weniger RAM/VRAM meldet. Die Allowlist des Agenten bleibt lokal: Die Zentrale kann ihm kein Modell aufzwingen, das dort nicht freigegeben ist.
- Ein integrierter Hugging-Face-Login für geschützte Dateien ist nicht vorhanden; eine vom Modellanbieter geforderte Zugangsfreigabe wird nicht umgangen.

## Sicherheitsgrenzen im Betrieb

Diese Punkte sind bekannt und bewusst so; planen Sie sie im Betrieb ein.

- **Eigene CA der Zentrale**: Der private Schlüssel `pki/ca.key` liegt im Datenverzeichnis und in jeder Sicherung. Das CA-Zertifikat daher nur anwendungsbezogen vertrauen (`NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`, `ki-basis env`), nicht im Zertifikatsspeicher des Betriebssystems verteilen. Sicherungen wie Schlüsselmaterial aufbewahren (verschlüsselter Speicher, beschränkter Zugriff).
- **Gemeinsames Dienstkonto**: Zentrale und Agent laufen auf demselben Rechner unter demselben Dienstkonto (Linux `ki-basis`, Windows LocalService). Die Engine liest Modelldateien; geben Sie Modelle der offenen Bibliothek nur von vertrauenswürdigen Anbietern frei, oder betreiben Sie Agenten mit Bibliotheksmodellen auf eigenen Rechnern.
- **Audit-Protokoll wächst**: Das Audit ist manipulationssicher verkettet und wird nie gekürzt; Datenbank und Sicherungen wachsen mit der Nutzung (grob 1–2 KB je Anfrage). Speicherplatz einplanen und `audit-export` samt Prüfanker regelmäßig extern ablegen.
- **Installationspakete unsigniert, Updates manuell**: Windows SmartScreen und macOS Gatekeeper warnen. Die Zentrale meldet neue Versionen nur (signiertes Manifest), installiert aber nichts.
- **GPU-Betrieb**: Vulkan, CUDA und Metal sind in CI nur mit Software-GPU geprüft. Vor dem Produktivbetrieb `validation/gpu/` auf der Kundenhardware ausführen.
- **Agentenzertifikate** gelten 90 Tage und erneuern sich selbst; ein Agent, der länger offline ist, muss neu verbunden werden. Rechnerzeit per NTP synchron halten.
- **Ollama-Port** (optional, Standard aus): unverschlüsseltes HTTP; jeder Client im erlaubten Netz handelt als der eingestellte Schlüssel. Nur in vertrauenswürdigen Netzen einschalten.

## Sicherung und Wiederherstellung

- **Zentrale sichern** (Dashboard): privater ZIP-Download mit Konfiguration, PKI und konsistenter SQLite-Sicherung einschließlich WAL und Einstellungen (also auch Schlüssel und Netzwerkfreigabe), nur für Administratoren. Alternativ bei beendeter Zentrale das gesamte Datenverzeichnis kopieren.
- **Agent-Einstellungen sichern** (Agentenfenster): ZIP mit Identität (`agent.json`, enthält den privaten Geräteschlüssel) und Einstellungen. Eine Identität darf nie auf zwei Rechnern gleichzeitig laufen; die vorherige Instanz muss aus sein.
- Modelle, Laufzeiten, SSH-Schlüssel und Systemkonfiguration werden nicht mitgesichert. Archive sind **unverschlüsselt** und enthalten Geheimnisse: nicht in Git oder ungeschützte Ordner legen. Prüfsummen je Datei erkennen Beschädigung, ersetzen aber weder Verschlüsselung noch einen vertrauenswürdigen Aufbewahrungsort.
- **Wiederherstellen:** `ki-basis restore --archive ki-basis-zentrale-backup.zip --dir /neuer/datenordner` in einen **leeren** Zielordner (bei laufendem Dienst vorher beenden), danach die Zentrale dort starten (`ki-basis service install zentrale --dir …` oder `quickstart`). Die Prüfung umfasst die Audit-Kette und zusammengehörige PKI-Dateien. Im Agentenfenster gibt es dieselbe Funktion für Zentralen- und Agentensicherungen. Externe Knoten-CA-Dateien und Umgebungsvariablen aus eigenen statischen Konfigurationen müssen separat bereitgestellt werden.
- Die Schlüssel und die Netzwerkfreigabe liegen in der Datenbank und sind damit in der Sicherung enthalten. Hosts der Freigabe, die auf dem neuen Rechner nicht existieren, verwirft die Zentrale beim Start.
- **Größe und Platz:** Die Sicherung wächst mit dem Audit-Protokoll (etwa 1,4 KB je Anfrage). Datenbanken bis 64 GiB werden gesichert und wiederhergestellt; darüber schlägt die Sicherung sofort mit einem Fehler fehl. Beim Wiederherstellen müssen im Zielordner die entpackte Größe plus 256 MiB frei sein, sonst bricht die Wiederherstellung vor dem Schreiben mit einer Platzmeldung ab. Platz für Sicherung (temporär) und Wiederherstellung einplanen.

## Aktualisieren

Ausführlich in [UPGRADE.md](UPGRADE.md). Kurz:

1. **Zuerst die Zentrale, dann die Agenten.** Die Zentrale ignoriert unbekannte Felder und Zustände neuerer Agenten (tolerantes Lesen), sodass ein Agent einer neueren Version nicht mehr an einem 400 scheitert; ältere Zentralen lehnen solche Berichte weiterhin ab. Die Reihenfolge Zentrale zuerst bleibt Pflicht.
2. **Sichern** (siehe oben). Ein Rückweg auf eine ältere Programmversion ist nach dem Schema-Upgrade nicht vorgesehen.
3. **Datenbank-Schema v4.** Beim ersten Start einer neuen Zentrale mit bestehender Datenbank legt sie `<Datenbank>.pre-v4.bak` an (im verwalteten Betrieb `gateway.db.pre-v4.bak` neben der Datenbank) und migriert dann. Ältere Programmversionen können eine v4-Datenbank **nicht** öffnen (kein Downgrade).
4. Die Pakete aktualisieren sich nicht von selbst; neues Paket installieren (MSI/pkg/deb/rpm). Ein Update aus dem Dashboard ist geplant, aber nicht vorhanden.

## Anhang: Ohne GUI

Für Automatisierung, Container und Rechner ohne Browser. Unter Windows `ki-basis.exe`.

**Zentrale lokal, ohne Dienst:** `./ki-basis quickstart --dir ./Daten --open-browser` (Alias `zentrale`). Legt Konfiguration, Zertifikate und `access.json` an und öffnet das Dashboard. Mit `--port` (Dashboard) und `--gateway-port` (API) lassen sich die Ports ändern (bei einer bestehenden Installation gilt die Rangfolge aus [Netzwerk freigeben](#netzwerk-freigeben)). Einen zusätzlichen Administratorschlüssel erzeugt `./ki-basis admin-key --config ./Daten/config.json --out ./Daten/admin-access.json`; er wird nie ins Terminal geschrieben.

**Zentrale mit eigener Konfigurationsdatei (statisch):**

```sh
./ki-basis init-tls --dir pki --host gateway.firma.intern   # Installations-CA und Gateway-Zertifikat; überschreibt nichts
./ki-basis keygen                                           # Ausgabe: key und sha256; nur den Hash in die Konfiguration
cp examples/config-agents.json config.local.json            # Hash eintragen, listen z. B. 0.0.0.0:8443, tls_cert, tls_key
./ki-basis serve --config config.local.json
```

`--host` muss der Name sein, den die Clients verwenden. Ein Listener außerhalb von Loopback verlangt TLS. Die Konfiguration darf keine unbekannten Schlüssel enthalten. In diesem Betrieb lassen sich Schlüssel nur über die Datei ändern (und sind im Dashboard schreibgeschützt), und das Netzwerk-Panel antwortet `managed_by_config_file`. Statische Modellserver tragen Sie unter `nodes` ein (`id`, `url`, `model`, `upstream_model`, `revision`, `capacity`; für andere Rechner HTTPS, optional `ca_file`, `key_env`, `"embedding": true` für einen Embedding-Server mit beliebigem Alias); Gateway-Schlüssel werden nie an die Engine weitergereicht.

Sinnvolle Grenzwerte für Claude Code (Standardwerte): `"timeout_seconds": 900`, `"max_body_bytes": 8388608`, `"max_output_tokens": 32768`. Warteschlange: `queue_max` (Standard 256), `queue_max_per_key` (Standard `min(queue_max, max(4, queue_max/2))`), `queue_wait_seconds` (Standard `min(120, timeout_seconds)`).

**Agent von Hand anmelden:**

```sh
./ki-basis join-token --config config.local.json --node-id gpu-02 --connection outbound \
  --model gemma-4-26b-a4b --upstream-model gemma-4-26b-a4b --revision <REVISION> \
  --model-sha256 <SHA256_DER_GGUF> --capacity 1       # Ausgabe: einmaliger Token (nicht in Logs oder Git)
read -r -s -p 'Join token: ' t; printf '%s' "$t" | ./ki-basis agent join \
  --gateway https://zentrale:8443 --ca ca.crt --state data/agent.json --token-stdin; unset t
./ki-basis agent run --state data/agent.json --listen 0.0.0.0:8091 --engine http://127.0.0.1:8081 \
  --engine-binary /pfad/llama-server --model-file /pfad/modell.gguf --context-size 32768
```

`--capacity` ist die Freigabe (1 bis 128). Für einen direkt erreichbaren Agent statt `--connection outbound` `--url https://agent:8091` angeben. `--context-size` gilt **pro Slot** (512 bis 131072, Standard 4096); der Gesamtkontext der Engine ist Slots × Wert. Im Direktbetrieb gibt es genau eine Instanz, keine automatische Anpassung und keinen Laufzeit-Download. Die Engine startet mit festen Parametern ohne Shell: `--fit on`, `-fa on`, KV-Cache `q8_0` (`f16` bei Kopfdimensionen, die nicht durch 32 teilbar sind), `--kv-unified`, `--parallel <Slots>`, `--cache-reuse 256`, `--jinja`, `--metrics`. Ein neuer zufälliger Engine-Schlüssel pro Start schützt den Loopback-Port. Nach fünf erfolglosen Starts in Folge endet der Agent (Wartezeit 1, 2, 4, 8 s). `--cache-reuse` erlaubt der Engine, übereinstimmende Teile eines verschobenen Prompts im KV-Cache wiederzuverwenden (Mindestblockgröße 256 Token, fest eingestellt).

**Weitere Befehle:** `./ki-basis node-list --config …`, `node-revoke --config … --node-id gpu-02`, `audit-verify --config …`, `audit-export --config … > audit.jsonl` (bei verwalteter Installation liegt die Konfiguration im Datenverzeichnis als `config.json`), `agent-bootstrap` (Cloud-init und eigene Verteilwerkzeuge), `restore` (siehe Sicherung), `web-preview` (schreibgeschützter Browser-Proxy; mit `--management` nur auf Loopback). Der Agent im Browser-losen Betrieb: `./ki-basis agent-ui --dir /pfad/agent --open-browser=false` gibt einen lokalen Link aus, der über einen geschützten Zugang geöffnet werden kann.
