# UI-Vorschau (Mock-Gateway)

Dashboard ohne echtes Gateway ansehen und fotografieren. Nur Node und das vorinstallierte `playwright` nötig.

- Server: `node scripts/ui_preview/server.cjs [--port 4173] [--scenario busy|empty|unreachable]  (unreachable: /healthz antwortet 503, Daten bleiben sichtbar)`, dann `http://127.0.0.1:4173`, Login mit beliebigem `kb_...`-Schlüssel.
- Assets werden bei jeder Anfrage von der Platte gelesen (Änderungen sofort sichtbar).
- Screenshots: `node scripts/ui_preview/shoot.cjs [Zielordner] --scenario busy --label vorher` (startet den Server selbst, Port 4174; Standardziel `/tmp/ui-shots/<label>`).
- Hash-Routen: `--routes "#/uebersicht,#/server"` (je Route ein Bild, 1440x900 und 390x844).
- Ohne `--routes`: abgemeldet, angemeldet und nach Klick auf `#load-audit`.
- Konsolenfehler und CSP-Verstöße werden am Ende ausgegeben.
- Agent-Seite: `http://127.0.0.1:4173/agent` (agent.html + agent.js, ohne Mock-Daten); `shoot.cjs` fotografiert sie mit, abschaltbar mit `--agent no`.
