# Chat für Endanwender mit Open WebUI

KI-Basis hat keine eigene Chat-Oberfläche für Endanwender. Dieses Rezept zeigt, wie Sie [Open WebUI](https://github.com/open-webui/open-webui) als Chat-Oberfläche vor die Zentrale setzen. Open WebUI ist ein eigenes Produkt: KI-Basis liefert es nicht aus und prüft es nicht.

**Prüfstatus.** Die Seite der KI-Basis-Zentrale (OpenAI-kompatibler Endpunkt `/v1`, Bearer-Schlüssel, `GET /v1/models`, SSE-Streaming, strenge Feldprüfung) ist im Code verifiziert. Die Bedienung und die Einstellungen von Open WebUI sind **nicht gegen eine laufende Open-WebUI-Instanz getestet**; Namen von Menüs und Umgebungsvariablen stammen aus der Open-WebUI-Dokumentation und können sich zwischen Versionen ändern. Abschnitte mit „nicht geprüft“ vor dem Produktiveinsatz in einer Testinstanz bestätigen.

## Was Sie brauchen

- Die Zentrale ist im Netzwerk erreichbar ([BETRIEB.md](../BETRIEB.md#netzwerk-freigeben)), mindestens ein Modell läuft (Status „Bereit“).
- Ein **eigener API-Schlüssel für diese Open-WebUI-Instanz** (Dashboard → API-Schlüssel, Typ Anwendung, Besitzer z. B. `open-webui`). Ein Schlüssel pro Instanz hält Audit und Widerruf sauber getrennt.
- Die CA-Datei der Zentrale (im Dashboard unter „Im Netzwerk freigeben“ herunterladen), solange die Zentrale mit der Installations-CA arbeitet.

## Verbindung einrichten

Open WebUI spricht jeden OpenAI-kompatiblen Endpunkt an. Eintragen (als Open-WebUI-Administrator, Bereich „Verbindungen“ der Admin-Einstellungen, nicht geprüft):

| Feld | Wert |
|---|---|
| URL | `https://<zentrale>:8443/v1` (Basis-URL **mit** `/v1`) |
| Authentifizierung | Bearer, Schlüssel = der Schlüssel dieser Instanz |
| Modelle | erscheinen automatisch aus `GET /v1/models`; optional per Filter auf die gewünschten Aliase einschränken |

Alternativ per Umgebung beim Start von Open WebUI (nicht geprüft):

```sh
docker run -d --name open-webui -p 3001:8080 -v open-webui:/app/backend/data \
  -e OPENAI_API_BASE_URL=https://zentrale.firma.intern:8443/v1 \
  -e OPENAI_API_KEY=kb_... \
  -e ENABLE_OLLAMA_API=false \
  ghcr.io/open-webui/open-webui:main
```

Den Schlüssel nicht in Skripten oder Compose-Dateien im Repository ablegen, sondern als Docker-Secret oder aus einer geschützten Umgebungsdatei lesen.

`X-User-ID` muss nicht gesetzt werden: Die Identität im Audit ist der Besitzer des Schlüssels.

## Zertifikat der Zentrale vertrauen

Die Zentrale verwendet standardmäßig ein Zertifikat der eigenen Installations-CA. Open WebUI muss dieser CA vertrauen, sonst scheitert die Verbindung mit einem TLS-Fehler. Üblicher Weg bei einem Python-Dienst: die CA-Datei in den Container einbinden und per `SSL_CERT_FILE` (und `REQUESTS_CA_BUNDLE`) darauf zeigen (nicht geprüft). Die Prüfung abzuschalten (`AIOHTTP_CLIENT_SESSION_SSL=false`) ist technisch möglich, aber nicht empfohlen. Wenn Open WebUI auf demselben Rechner wie die Zentrale läuft, gilt weiterhin: den Zertifikats-Host (Name oder IP) angeben, der im Zertifikat steht (Dashboard → Im Netzwerk freigeben → Hosts).

## Anmeldung der Endanwender

KI-Basis kennt Endanwender nicht; es kennt Schlüssel. Wer sich im Browser anmeldet, entscheidet Open WebUI:

- Open WebUI hat eine eigene Benutzerverwaltung und kann Anmeldung über OIDC/SSO anbinden (Einstellungen der Open-WebUI-Dokumentation, nicht geprüft). **Das ist die Anmeldung der Endanwender**; KI-Basis ist daran nicht beteiligt. Ein SSO von KI-Basis selbst ist geplant, aber nicht vorhanden.
- Gegenüber der Zentrale tritt Open WebUI immer mit dem **einen** Schlüssel auf. Das Audit zeigt daher den Besitzer des Schlüssels, nicht die einzelnen Chat-Nutzer. Eine Zuordnung pro Chat-Nutzer würde voraussetzen, dass Open WebUI oder ein vorgeschalteter Proxy den Header `X-User-ID` je Nutzer setzt; das ist nicht eingerichtet und nicht geprüft. Die Header, die Open WebUI optional weiterreicht, heißen anders und werden von KI-Basis ignoriert.

## Datenschutz

- **Chat-Inhalte liegen in Open WebUI, nicht in KI-Basis.** Open WebUI speichert Unterhaltungen in seiner eigenen Datenbank (im Beispiel im Docker-Volume `open-webui`). KI-Basis speichert weiterhin nur Metadaten im Audit (Zeit, Schlüssel, Modell, Tokenzahlen, Ergebnis), keine Prompts oder Antworten.
- Sicherung, Aufbewahrung, Löschung und Zugriffsrechte auf diese Daten gehören damit zum Betrieb von Open WebUI und gehören in dessen Datenschutzkonzept; das KI-Basis-Backup enthält sie nicht.
- Die Zentrale hält Open-WebUI-Anfragen genauso wie alle anderen: Prompts gehen an die Engine des gewählten Knotens und werden dort nicht protokolliert.

## Bekannte Stolperstellen

- **Strenge Feldprüfung.** Die Zentrale weist Anfragen mit unbekannten Feldern mit 400 `invalid_request` ab (Liste in [README.md](../README.md#api-in-kürze)). Sendet Open WebUI zusätzliche Parameter (benutzerdefinierte erweiterte Parameter in Modell- oder Chat-Einstellungen), scheitert die Anfrage. Dann diese Parameter entfernen; die Fehlermeldung nennt das Feld. Ob die Standardanfragen der aktuellen Open-WebUI-Version vollständig durchgehen, wurde **nicht** getestet.
- **Zusatzanfragen.** Open WebUI erzeugt standardmäßig zusätzliche Anfragen für Titel, Tags und Vorschläge an dasselbe Modell. Sie belegen Slots und verlängern die Wartezeit, besonders auf CPU. Diese Funktionen in den Open-WebUI-Einstellungen abschalten oder ein kleines Modell dafür wählen (nicht geprüft).
- **Wartezeit auf CPU.** Antworten können beim ersten Aufruf lange dauern; `timeout_seconds` der Zentrale (Standard 900) und das Zeitlimit von Open WebUI müssen zusammenpassen.
- **Kontext.** Lange Chats wachsen mit jeder Nachricht; passt der Prompt in keinen Slot, antwortet die Zentrale mit 400 `context_too_large` ([FEHLERCODES.md](../FEHLERCODES.md)).
- **429 `model_busy`.** Viele gleichzeitige Nutzer teilen die Slots der Knoten. Slots, Kapazität oder Knoten ergänzen ([BETRIEB.md](../BETRIEB.md#kapazität-ändern)).
