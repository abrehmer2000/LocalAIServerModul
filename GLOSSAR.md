# Glossar

Diese Begriffe werden in allen Betriebsdokumenten einheitlich verwendet.

| Begriff | Bedeutung |
|---|---|
| **Zentrale** | Der Prozess `ki-basis serve` beziehungsweise `quickstart`: API-Gateway, Verwaltungsschnittstelle (`/admin/`, `/internal/`), Dashboard, Audit-Datenbank und Installations-CA. Pro Installation gibt es genau eine Zentrale. |
| **Gateway** | Der API-Teil der Zentrale (`/v1/chat/completions`, `/v1/messages`, `/v1/models`, `/v1/status`). In Konfigurationsschlüsseln und Fehlermeldungen heißt er „gateway“. Im Betriebstext sind Zentrale und Gateway derselbe Prozess; „Gateway“ steht, wenn es um die API und ihr Verhalten geht. |
| **Agent** | Der Prozess `ki-basis agent run` (oder der lokale Agent aus dem Paket) auf einem Modellserver. Er verbindet den Rechner mit der Zentrale, lädt Modelle, startet und überwacht `llama-server` und meldet Zustand und Kapazität. |
| **Knoten** | Ein in der Zentrale angemeldeter Modellserver, also eine Geräteidentität mit Agent. Auch eine statisch in `nodes` konfigurierte Engine zählt als Knoten (Zustand „statisch konfiguriert“). Ein Knoten bedient genau einen öffentlichen Modellalias. |
| **Instanz** | Ein einzelner `llama-server`-Prozess. Ein Knoten hat meist eine Instanz; auf einem Rechner mit mehreren GPUs startet der Agent eine Instanz pro GPU (Ports Engine-Port + Index). |
| **Slot** | Ein paralleler Anfrageplatz einer Instanz (`--parallel`). Ein Slot bearbeitet zu einer Zeit genau eine Anfrage. |
| **Kontext pro Slot** | Die Kontextlänge in Tokens, die ein Slot mindestens garantiert bekommt. Der Gesamtkontext einer Instanz ist Slots × Kontext pro Slot. |
| **Kapazität** | Die Zahl gleichzeitiger Anfragen, die die Zentrale an einen Knoten vergibt. Bei Agenten entspricht sie den gemeldeten Slots, begrenzt durch die Freigabe. Bei statischen Knoten ist es der Wert `capacity` aus der Konfiguration. |
| **Freigabe** | Die vom Administrator beim Anmelden festgelegte Obergrenze der Kapazität eines Agenten (`join-token --capacity`, im Dashboard „Gleichzeitige Anfragen auf diesem Server“). Der Agent kann sie nicht erhöhen; gemeldete Slots darüber werden auf die Freigabe gekappt. |
| **Join-Token** | Einmaliges, zehn Minuten gültiges Anmeldegeheimnis (`jt_…`) für einen neuen Knoten. Im Dashboard steckt es in der Verbindungsdatei `connection.json`. |
| **Verbindungsmodus** | `outbound` (ausgehend): der Agent baut die Verbindung zur Zentrale auf und braucht keinen offenen Port. `direct` (direkt): die Zentrale verbindet sich per mTLS zum Agent-Port. |
| **Modellalias** | Der öffentliche Modellname gegenüber den Clients (z. B. `gemma-4-26b-a4b`). Mehrere Knoten mit demselben Alias sind Replikate. |
| **Revision** | Vom Betreiber vergebene Kennung für Modellprüfsumme, Quantisierung und Engine-Version. Alle Knoten eines Alias müssen dieselbe Revision haben. |
| **Modellklasse** | Einordnung eines Katalogeintrags: `standard` oder `gross`. Sie steuert nur die Anzeige und Hinweise im Dashboard, nicht das Routing. |
| **Katalog** | Feste Allowlist herunterladbarer Modelle. Eingebaut ist die Gemma-4-Familie; weitere Einträge stehen in `catalog.local.json`. |
| **Profil (automatisch)** | Die vom Agent aus Hardware (RAM, VRAM, Kerne) und Modell berechneten Slots, Kontext pro Slot, KV-Typ und GPU-Modus. Siehe [BETRIEB.md](BETRIEB.md). |
| **Report** | Der Zustandsbericht des Agents im Heartbeat: Zustand, Fehlercode, Hardware, Slots, Kontext, Geschwindigkeit, Engine-Version. |
| **Import-Reservierung** | Eine Anwendung meldet einen laufenden Import an (`/v1/import-leases`). Bis sie ihn beendet, hält die Zentrale kein laufendes Modell an. |
| **Heartbeat / Lease** | Der Agent meldet sich regelmäßig. Die Zentrale vergibt eine Routing-Freigabe (Lease) von 20 Sekunden; ohne Heartbeat läuft sie ab und der Knoten wird nicht mehr genutzt. |
| **Warteschlange** | Faire Warteschlange je Modell in der Zentrale für Anfragen, die gerade keinen freien Slot finden. Fair reihum über API-Keys, dann über Benutzer-IDs. |
| **Priorität** | `X-Priority: background` markiert Batch-Anfragen. Sie nutzen nur Kapazität, auf die keine interaktive Anfrage wartet. |
| **Affinität** | Konsistentes Routing derselben Unterhaltung auf denselben Knoten beziehungsweise dieselbe Instanz, damit der Prompt-Cache der Engine wirkt. Übertragen wird nur ein Hash (`X-KI-Affinity`), nie Inhalt, und nur an Agenten. |
| **KV-Cache** | Zwischenspeicher der Engine pro Token des Kontexts. Er bestimmt den Speicherbedarf zusammen mit Slots × Kontext pro Slot. |
| **Hysterese** | Der Agent reagiert auf geänderte Hardware erst nach zwei gleichen Messungen im Abstand von 60 Sekunden. |
| **Audit** | Die hash-verkettete SQLite-Ereignisliste der Zentrale. Sie enthält Metadaten, keine Inhalte. |
| **Unter-Benutzer** | Der optionale pseudonyme Header `X-User-ID`. Er benennt einen Endnutzer hinter einem Schlüssel; das Gateway prüft nur das Format. Im Audit steht er als `sub_user`. |
| **Key-Inhaber** | Der Besitzer eines API-Schlüssels. Er ist die Identität einer Anfrage und steht im Audit als `user_id`. |
| **Laufzeit** | Das Inferenzprogramm `llama-server` (llama.cpp), das der Agent selbst herunterlädt oder das manuell importiert wird. Nicht zu verwechseln mit der Engine als laufendem Prozess. |
