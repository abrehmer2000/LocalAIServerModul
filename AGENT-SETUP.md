# Weitere Modellserver per Agent hinzufügen

Für die Anmeldung und Modellverwaltung über den Browser siehe [DASHBOARD-SETUP.md](DASHBOARD-SETUP.md). Die folgenden Schritte beschreiben weiterhin den direkten CLI-Modus.

Die Registrierung funktioniert in der laufenden Zentrale. Jeder Knoten hat eine eigene Geräteidentität.
Ein Join-Token ist zehn Minuten gültig und einmal verwendbar. Die Registrierung ist an Adresse,
Modell, Revision und Kapazität (Freigabe) gebunden; der Agent kann diese Angaben nicht selbst erweitern.
Begriffe: [GLOSSAR.md](GLOSSAR.md). Betrieb und Wachstum: [BETRIEB.md](BETRIEB.md).

Es gibt zwei Verbindungsmodi:

- **direkt** (Standard von `join-token`): Die Zentrale verbindet sich per mTLS mit dem Agent-Port (`--listen`). Beide Rechner müssen sich erreichen.
- **ausgehend** (`join-token --connection outbound`, Standard im Dashboard): Der Agent baut die Verbindung zur Zentrale selbst auf. Auf dem Agent-Rechner ist kein eingehender Port nötig, `--url` entfällt (Platzhalter `https://agent.invalid`) und `--listen` wird ignoriert. Anfragen werden über authentifizierte Verbindungen des Agents zugestellt.

## 1. Gateway einmalig vorbereiten

Im Gateway-Arbeitsverzeichnis:

```sh
./bin/ki-basis init-tls --dir pki --host 127.0.0.1
./bin/ki-basis keygen
```

Bei getrennten Rechnern `--host` auf den tatsächlichen DNS-Namen oder die IP des Gateways setzen.
`init-tls` legt eine eigene Installations-CA an und überschreibt keine vorhandenen Dateien.
`pki/ca.key` und `pki/gateway.key` bleiben ausschließlich auf dem Gateway.

`examples/config-agents.json` nach `config.local.json` kopieren und den Key-Hash einsetzen.
Für Netzwerkzugriff den Listener beispielsweise auf `0.0.0.0:8443` setzen;
das Gateway-Zertifikat muss den tatsächlich verwendeten Hostnamen abdecken.

```sh
./bin/ki-basis serve --config config.local.json
```

Die öffentliche Datei `pki/ca.crt` über einen vertrauenswürdigen Weg auf den Modellserver kopieren.
Sie ist kein Geheimnis, ihre Echtheit muss aber gesichert sein. Niemals die CA-Privatschlüssel kopieren.
API-Clients müssen dieser CA ebenfalls vertrauen.

## 2. Join-Token am Gateway erstellen

Das Gateway darf währenddessen weiterlaufen. Dieses Kommando ist eine lokale Verwaltungsaktion;
der Betriebssystemzugang und die Dateirechte schützen die Berechtigung.

```sh
./bin/ki-basis join-token --config config.local.json \
  --node-id gpu-02 \
  --url https://192.168.10.22:8091 \
  --model gemma-4-26b-a4b \
  --upstream-model gemma-4-26b-a4b \
  --revision MODELLHASH-QUANTISIERUNG-ENGINEVERSION \
  --model-sha256 SHA256_DER_GGUF_DATEI \
  --capacity 1
```

`--capacity` ist die **Freigabe**, also die Obergrenze der Slots (1 bis 128; Standard 1). Setzen Sie sie mindestens auf die Zahl der Slots, die der Knoten nutzen soll: Der Agent meldet seine tatsächlichen Slots, die Zentrale kappt sie auf die Freigabe. Im direkten CLI-Betrieb startet der Agent genau so viele Slots, wie die Freigabe vorgibt.

Modell-Prüfsumme unter Linux: `sha256sum modell.gguf`.
Unter PowerShell: `(Get-FileHash .\modell.gguf -Algorithm SHA256).Hash.ToLower()`.

Die JSON-Ausgabe enthält den einmaligen Token. Nicht in Git, gemeinsam genutzte Logs oder Tickets übernehmen.
Jeder Knoten bekommt eine eindeutige ID; eine widerrufene ID wird nicht wiederverwendet.
Replikate desselben öffentlichen Modells müssen dieselbe deklarierte Revision verwenden.
Für einen Agenten im Modus „ausgehend“ zusätzlich `--connection outbound` angeben und `--url` weglassen.
`--model-sha256` ist für eine vom Agent gestartete Engine verpflichtend.

## 3. Modellserver registrieren

**Mindestversion:** llama.cpp ab Build b8000 (oder Version 1.0.0+), wegen `--fit`, `-fa on`, `--kv-unified`, `--jinja`, `--metrics`, `--n-cpu-moe` und `/v1/messages`. Der Runtime-Import lehnt ältere Archive mit `runtime_too_old` ab; nicht erkennbare Versionen (eigene Builds) werden mit Warnung zugelassen.

Auf dem Modellserver sind die ausführbare KI-Basis-Datei, `llama-server`, das gewünschte GGUF-Modell
und die öffentliche CA-Datei erforderlich. Für neue ausgehende Agenten sind Browser-Einrichtung, Starter und Katalogdownload verfügbar; siehe DASHBOARD-SETUP.md.

Bash, Token interaktiv ohne Echo oder Aufnahme des Wertes in die Befehlshistorie einlesen:

```sh
read -r -s -p 'Join token: ' taskJoinToken
printf '%s' "$taskJoinToken" | ./ki-basis agent join \
  --gateway https://192.168.10.10:8443 \
  --ca ca.crt --state data/agent.json --token-stdin
unset taskJoinToken
```

PowerShell:

```powershell
$taskJoinSecret = Read-Host 'Join token' -AsSecureString
[System.Net.NetworkCredential]::new('', $taskJoinSecret).Password | .\ki-basis.exe agent join `
  --gateway https://192.168.10.10:8443 `
  --ca ca.crt --state data/agent.json --token-stdin
Remove-Variable taskJoinSecret
```

`data/agent.json` enthält den privaten Geräteschlüssel. Unter Windows die ACL des Verzeichnisses
auf das Dienstkonto und berechtigte Administratoren begrenzen; Unix-Dateien werden mit Modus 0600 angelegt.
Eine bestehende Identität wird beim Join nicht überschrieben.
Wenn die Registrierung serverseitig erfolgreich war, aber die Antwort oder die lokale Datei verloren ging,
den Knoten widerrufen und mit neuer ID sowie neuem Token registrieren.

## 4. Agent und Modell starten

```sh
./ki-basis agent run --state data/agent.json \
  --listen 0.0.0.0:8091 \
  --engine http://127.0.0.1:8081 \
  --engine-binary /pfad/llama-server \
  --model-file /pfad/modell.gguf \
  --context-size 32768
```

`--context-size` gilt **pro Slot** (Standard 4096, erlaubt 512 bis 131072). Der Gesamt-Kontext der Engine ist Slots x Wert
(Slots = Freigabe aus dem Join-Token), z. B. 2 Slots x 32768 = 65536. Mehr Kontext braucht
entsprechend mehr RAM/VRAM für den KV-Cache. Claude Code benötigt mindestens 32768 pro Slot.
Beim Umstieg von älteren Versionen siehe das Rechenbeispiel in [UPGRADE.md](UPGRADE.md#--context-size-gilt-jetzt-pro-slot).

Die Engine wird mit festen Parametern gestartet: `--fit on` (GPU-Aufteilung automatisch), `-fa on` (Flash Attention),
KV-Cache `q8_0` (`--cache-type-k/v`; `f16`, wenn die Kopfdimension des Modells nicht durch 32 teilbar ist),
`--kv-unified` (gemeinsamer KV-Pool), `--parallel <Slots>`, `--threads`/`--threads-batch` (physische Kerne),
`--ctx-size` = Slots x Kontext pro Slot sowie `--jinja` und `--metrics`. Mit `--kv-unified` meldet llama-server in `/props` den gesamten
Pool als `n_ctx`; der Agent teilt ihn durch die Slot-Zahl und meldet den garantierten Kontext pro Slot.
Ein einzelner Slot darf bei freiem Pool mehr als diesen Wert nutzen.

Der Agent setzt für jeden Start einen neuen zufälligen Engine-Schlüssel (`LLAMA_API_KEY` über die Umgebung). Direkte Aufrufe des Loopback-Engine-Ports ohne Schlüssel erhalten 401; eine extern gestartete llama-server-Instanz mit eigenem `--api-key` hinter dem Agent wird nicht unterstützt. Metriken des Gateways: `/admin/metrics`, siehe [BETRIEB.md](BETRIEB.md#monitoring-adminmetrics).

Im direkten CLI-Modus ist der Wert fest: Slots x Kontext pro Slot muss samt KV-Cache zu RAM/VRAM passen, eine
automatische Anpassung gibt es nicht. Im Dashboard-Modus (verwalteter Pfad) wählt der Agent Slots, Kontext und
GPU-Aufteilung dagegen automatisch aus Hardware und Modell; die Tabelle steht in
[BETRIEB.md](BETRIEB.md#automatische-profile). Claude Code braucht dort mindestens 32768 pro Slot; die Automatik
wählt auf einer GPU, auf der das Modell Platz hat, bis zu 32768, auf CPU 16384. Reicht das nicht, den Kontext pro Slot in den
Start-Einstellungen des Dashboards auf 32k erhöhen.


Unter Windows entsprechend `ki-basis.exe` und einen Pfad zu `llama-server.exe` verwenden.
Der Agent prüft die Modell-Prüfsumme und startet die Engine mit festen Argumenten ohne Shell.
Der Engine-Port muss frei sein. Im hier beschriebenen direkten CLI-Modus gibt es genau eine Instanz und keine CPU/GPU-Auswahl (`--fit on`). Der Dashboard-Modus unterstützt CPU beziehungsweise GPU, mehrere GPUs mit einer Instanz je GPU (Ports Engine-Port + i) und eine automatische Neuerkennung der Hardware.
Engine-Standardausgabe wird aus Datenschutzgründen nicht in Agent-Logs übernommen.
Nach fünf erfolglosen Starts in Folge endet der Agent mit Fehler (Wartezeit 1, 2, 4, 8 Sekunden; ein Lauf über 10 Minuten setzt den Zähler zurück). Die Ursache erscheint als fester Code, siehe [FEHLERCODES.md](FEHLERCODES.md). Bei regulärem Beenden wird der eigene Prozessbaum gestoppt.

Alternativ eine vorhandene lokale Engine verwenden: `--engine-binary` und `--model-file` weglassen.
Dann muss der Betreiber die korrekte Modellversion sicherstellen; eine Prüfung der Gewichtsdatei ist dem Agent nicht möglich.
Die vorhandene Engine wird beim Agent-Stopp nicht beendet.

## Netz und Bereitschaft

- **Direkter Modus**: Zentrale und Agent benötigen Netzwerkzugriff aufeinander. Den Agent-Port nur für die Zentrale freigeben.
- **Ausgehender Modus** (`--connection outbound`): Der Agent benötigt nur ausgehendes HTTPS zur Zentrale und keinen offenen Port. Auch hier muss die Zentrale mit passendem Zertifikat erreichbar sein; ein HTTP-Proxy davor muss TLS durchreichen.
- Die Engine selbst bleibt auf einer Loopback-IP.
- Gegenseitige TLS-Authentifizierung ist verpflichtend, auch beim lokalen Agent-Test.
- Nur die Gateway-Geräteidentität darf die Agent-API ansprechen; andere gültige Gerätezertifikate reichen nicht aus.
- Alle fünf Sekunden prüft der Agent `/health` und den erwarteten Modellnamen aus `/v1/models` der Engine.
- Ohne positive Bereitschaftsmeldung wird der Knoten nicht genutzt.
- Nach zwanzig Sekunden ohne Heartbeat läuft seine Routing-Freigabe ab.
- Bei Gateway-Neustart bleiben die Geräte registriert; sie müssen erneut einen Heartbeat senden.
- Bei Agent-Neustart wird die vorhandene Identität wiederverwendet; kein neuer Join erforderlich.

Der erste Stand unterstützt die durch `init-tls` erzeugte Gateway-Identität.
Die Trennung von kundeneigenem öffentlichem API-Zertifikat und internem Geräte-Zertifikat folgt später.

## Widerruf und Audit

```sh
./bin/ki-basis node-list --config config.local.json
./bin/ki-basis node-revoke --config config.local.json --node-id gpu-02
./bin/ki-basis audit-verify --config config.local.json
```

Widerruf wirkt ohne Neustart bei der nächsten Zuweisung, auch wenn `node-revoke` in einem anderen Prozess läuft (kein Zwischenspeicher); bereits laufende Antworten dürfen zu Ende laufen.
Join-Token-Ausgabe, Anmeldung und Widerruf werden gemeinsam mit der jeweiligen Datenänderung atomar gespeichert.
Der Audit enthält zusätzlich Bereitschaftswechsel, erkannte Heartbeat-Ausfälle und Zertifikatserneuerungen.
CLI-Verwaltungsaktionen enthalten den vom lokalen Betriebssystem gemeldeten Benutzernamen;
Geräteaktionen enthalten die überprüfte Geräteidentität. Das ersetzt noch keine zentrale Admin-Benutzerverwaltung.

Gerätezertifikate sind 90 Tage gültig und werden bei laufendem Agent ab 30 Tagen Restlaufzeit automatisch erneuert.
Alte Zugangsdaten bleiben nach erfolgreicher Erneuerung zehn Minuten übergangsweise gültig.
Abgelaufene Identitäten nach langer Offline-Zeit müssen neu registriert werden.
Das Gateway-Zertifikat gilt ein Jahr und die CA zehn Jahre; deren Erneuerungswerkzeuge sind noch offen.
Dies sind Sicherheitszertifikate, keine Softwarelizenz oder Ablaufprüfung der gekauften Anwendung.

## Wiederholbarer Inferenztest

```sh
python scripts/agent_smoke.py \
  --gateway bin/ki-basis \
  --engine /pfad/llama-server \
  --model /pfad/tinystories15M.gguf
```

Der Test registriert zwei Agenten nacheinander im laufenden Gateway. Beide starten echte Modellprozesse.
Er prüft Inferenz auf `/v1/chat/completions` und `/v1/messages` (streamend und nicht streamend), mTLS, Verteilung, Wiederanlauf nach Gateway-Neustart, Widerruf, Abmeldung, Prozessbeendigung und die Audit-Kette. Mit `--outbound` läuft derselbe Ablauf im ausgehenden Modus ohne Agent-Listener.
Alle Prozesse laufen dabei auf einem Rechner; getrennte Rechner und Windows-Laufzeit bleiben Pilotprüfungen. Ergebnisse und Voraussetzungen: [VALIDATION.md](VALIDATION.md#wiederholbarer-test-mit-echten-modellprozessen).

## Weitere Modelle (Modellklassen)

Der Downloadkatalog und die Datei `catalog.local.json` sind in der [README.md](README.md#weitere-modelle-modellklassen) beschrieben. Gateway und Agent müssen dieselbe Katalogdatei laden (`--catalog <Pfad>`; Standard neben der Konfiguration beziehungsweise neben `--state`).
