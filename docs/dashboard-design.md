# Dashboard-Design der Zentrale

Verbindliche Gestaltungsregeln für `internal/webui/assets`. Jede Entscheidung hat einen Grund; wer davon abweicht, schreibt den neuen Grund hier hinein.

## Haltung: ein Leitstand, kein SaaS-Template

Wer das Dashboard öffnet, betreibt KI auf eigenen Servern im eigenen Unternehmen: IT-Leitung oder Admin im Mittelstand. Die Frage beim Öffnen ist fast immer dieselbe: *Läuft alles, und wenn nicht, wo muss ich hin?* Das Dashboard ist deshalb ein **Leitstand**: ruhig, präzise, dicht genug für Fachleute, ohne Werbesprache, ohne Dekoration. Ein Problem ist das Einzige, was laut sein darf.

Daraus folgt:

- **Zustand vor Formular.** Jede Seite beginnt mit dem, was gerade ist. Eingaben öffnen sich erst, wenn man etwas ändern will.
- **Probleme kommen zum Nutzer.** Jede Warnung, die irgendwo im System entsteht, erscheint auch auf der Übersicht und führt mit einem Klick an die Stelle, wo man sie behebt.
- **Häufig vor selten.** Starten, Stoppen, Testen sind sofort da; Kontext, Slots, Revisionen liegen unter „Erweitert“.
- **Transparentes Verhalten.** Das Dashboard aktualisiert sich alle 10 s und pausiert, solange man ein Feld bearbeitet. Das war bisher unsichtbar und wird jetzt angezeigt (siehe Herzschlag).

## Struktur

Feste Seitenleiste (232 px, Markengrün) mit fünf Bereichen; jede Ansicht hat eine Adresse, damit Zurück-Taste, Lesezeichen und Deep-Links aus Hinweisen funktionieren.

| Adresse | Inhalt |
| --- | --- |
| `#/uebersicht` | Statusleiste, „Braucht Aufmerksamkeit“, Modelle im Betrieb, Schnellzugriff bzw. „Erste Schritte“ |
| `#/server` | Servertabelle, gesperrte Server eingeklappt am Ende |
| `#/server/<id>/<reiter>` | Serverdetail als eigene Seite, Reiter `ueberblick`, `betrieb`, `modelle`, `einstellungen` |
| `#/server/neu` | Assistent „Server hinzufügen“ als fokussierte Seite |
| `#/zugang/<reiter>` | Reiter `schluessel`, `anwendungen`, `testen` |
| `#/netzwerk` | Freigabe im Netzwerk, Ollama-Zugang (eingeklappt, offen wenn aktiv) |
| `#/system` | Updates, Sicherung, Audit-Protokoll |

**Server & Modelle.** Liste: eine Tabelle, ein Server pro Zeile, Reihenfolge nach Name und nie nach Zustand (nichts springt bei der Aktualisierung); die ganze Zeile führt zum Detail, der echte Link steht in der ersten Zelle. Detail: Kopf mit Status und *einer* Hauptaktion, die dem Zustand folgt (bereit → Testantwort prüfen, gestoppt → Modell starten, Fehler → Erneut starten, lädt → keine); auf dem Reiter „Betrieb“ entfällt sie, weil die Aktionen dort direkt darunter liegen. Der Servername steht als Seitentitel (Monospace) in der Kopfzeile, nicht doppelt auf der Seite. Der Reiter wird von der Adresse gesteuert (`role=tablist`, Pfeiltasten).

**Serverdetail als Seite, nicht als Seitenfenster.** Gründe: Hinweise verlinken direkt auf einen Reiter; „Modell hinzufügen“ ist selbst ein Dialog und würde sonst auf einem Overlay liegen; die Modell-Liste braucht Breite; die Zurück-Taste verhält sich wie erwartet.

Vor der Anmeldung: nur eine ruhige Anmeldeseite. Kein Werbe-Bereich.

Ohne Administratorrechte: Seitenleiste zeigt nur, was der Schlüssel darf (Übersicht, Zugang › Anwendungen und Testen); die Übersicht sagt in einer Zeile, warum der Rest fehlt.

## Tokens

Alle Werte als CSS-Variablen in `:root`; keine Farbe und kein Abstand außerhalb dieser Liste.

- **Text:** `--ink #1d2620`, `--ink-2 #4d5a51` (sekundär), `--ink-3 #737e76` (Meta, nur ≥ 12 px).
- **Flächen:** `--paper #f4f5f1` (App-Hintergrund), `--surface #fff`, `--surface-2 #f8f9f6` (Tabellenkopf, Code), `--line #e2e6df`, `--line-strong #cbd2c8`.
- **Marke:** `--brand #243d2c` (Seitenleiste, Hauptbutton), `--brand-hover #1a2e21`, `--brand-accent #9fd3a8` (aktiver Navigationsbalken auf dunklem Grund).
- **Status** (nur für Zustände, nie zur Dekoration), jeweils Text/Hintergrund: ok `#1f7a3d`/`#e5f3e8`, aktiv `#1d5fa8`/`#e6eef9`, Hinweis `#8a5a00`/`#fbf1dc`, Fehler `#b3261e`/`#fbe9e7`, neutral `#5f6b63`/`#eef0ec`.
- **Auf dunklem Markengrund** (Seitenleiste): `--on-brand #f4f5f1`, `--on-brand-2 #b6c5ba` für Text; Trenner und Hover sind Weiß mit 8–28 % Deckkraft (`color-mix`). Grund: die Statusfarben und `--ink-*` sind für hellen Grund berechnet.
- **Abstände:** 4, 8, 12, 16, 24, 32, 48 px.
- **Radien:** 6 px Bedienelemente, 10 px Karten, 999 px Pillen.
- **Schatten:** keiner auf Karten (Haarlinien gliedern, das ist ruhiger und dichter). Nur Overlays (Dialog, Menü) bekommen `0 12px 32px rgb(20 30 24 / .18)`, weil sie tatsächlich über der Seite liegen.
- **Schrift:** Systemschrift (keine externen Fonts: CSP und Offline-Betrieb). Stufen 12 Meta · 13 Tabelle · 14 Text · 16/600 Abschnitt · 22/650 Seitentitel · 28/600 Kennzahl. Alle Zahlen `font-variant-numeric: tabular-nums`, damit sich bei der 10-s-Aktualisierung nichts verschiebt.
- **Monospace** (`ui-monospace, "SF Mono", "Cascadia Mono", Consolas, monospace`) nur für Bezeichner, die man abtippt oder kopiert: Servernamen, Modellnamen, Schlüssel-IDs, URLs, Pfade.
- **Bewegung:** nur Dialog und Herzschlag, 150 ms; `prefers-reduced-motion` schaltet sie ab.

## Bausteine

Statusleiste (eine Fläche mit Haarlinien-Trennern statt vier schwebender Karten) · Status-Pille mit Punkt · Tabelle mit Zeilen-Hover und ganzer Zeile als Link · Reiter · `<dialog>` (nativ: Fokusfalle, Esc) · Klappbereich „Erweitert“ · Codeblock mit Kopieren · leerer Zustand mit genau einer Handlung · Inline-Meldung an der Aktion · Gefahrenzone.

**Buttons:** pro Ansicht höchstens eine Hauptaktion (gefüllt, Markengrün). Alles andere sekundär (Umriss). Gefahr: roter Text, abgesetzt, immer mit Bestätigung. Beschriftung = Verb + Objekt („Server starten“, nicht „OK“).

## Zustände

Jede Ansicht hat vier Zustände, die gestaltet sein müssen: **lädt** (ruhiger Platzhalter, kein Springen), **leer** (ein Satz, was fehlt, und ein Button, der es behebt), **Fehler** (was passiert ist und was man tun kann, an der Stelle der Aktion), **normal**. Gateway nicht erreichbar: rotes Band über dem Inhalt mit „Erneut versuchen“; die letzten Daten bleiben sichtbar, aber gedimmt.

## Statusvokabular

Eine Pille pro Server, aus den bestehenden Zuständen abgeleitet: **Bereit** (ok) · **Lädt 42 %** (aktiv, Prozent aus dem Download) · **Prüft** / **Startet** (aktiv) · **Bereitschaft** (neutral, lädt bei Bedarf) · **Gestoppt** (neutral) · **Wartet auf Agent** (Hinweis) · **Läuft auf CPU** (Hinweis) · **Fehler** (Fehler) · **Gesperrt** (neutral). Ergänzt, weil der Agent diese Zustände meldet: **Heruntergeladen** und **Verbunden** (neutral, Modell läuft nicht) sowie **Nicht erreichbar** (Fehler, nur bei Servern mit direkter Verbindung).

## Sorgfaltsdetails

1. **Herzschlag** in der Kopfzeile: „Live · vor 4 s aktualisiert“ mit pulsierendem Punkt bei jeder Aktualisierung; „Pausiert, während Sie bearbeiten“ wenn die Aktualisierung wegen eines offenen Feldes ruht; „Gateway nicht erreichbar“ in Rot.
2. **Hinweise mit Ziel:** jeder Eintrag in „Braucht Aufmerksamkeit“ hat einen Link genau auf den Reiter, der das Problem löst (z. B. CPU-Betrieb → `#/server/cpu-01/betrieb`).
3. **Erste Schritte** auf der Übersicht einer frischen Installation: Server hinzufügen → Modell starten → Anwendung verbinden, mit Haken aus dem echten Zustand; verschwindet, sobald alles erledigt ist.
4. **Seitenleisten-Zähler:** Zahl offener Probleme bei „Server & Modelle“, Punkt bei „System“, wenn ein Update vorliegt.
5. **Schlüssel einmalig anzeigen:** hervorgehobene Box, Kopieren mit „Kopiert“-Bestätigung, Schließen-Button „Gespeichert, schließen“, weil der Schlüssel nie wieder erscheint.
6. **Rückmeldung am Ort:** Erfolgsmeldungen erscheinen kurz in der Kopfzeile, Fehler bleiben an der Aktion stehen, bis man erneut handelt.

## Sprache

Sie-Form, Satzanfang groß, kurze Sätze. Eine Erklärzeile pro Abschnitt; Längeres unter „Mehr erfahren“. Warnungen mit Sicherheitsbezug (unverschlüsselter Ollama-Zugang, Schlüssel in Sicherungen) bleiben sichtbar. Einheiten mit Leerzeichen: „24 GB“, „48 Token/s“.

## Technische Regeln

- Kein Framework, keine externen Ressourcen. CSP verbietet Inline-Skripte und `style="…"`-Attribute; Stil nur über Klassen (JS darf `element.style` setzen).
- Modulmuster `KB.register` bleibt; neue Module unter `ui/` (Dateinamen `[a-z0-9-]+.js`).
- Bestehende Element-IDs bleiben erhalten, weil Logik und Tests sie nutzen.
- Die Aktualisierung alle 10 s baut DOM neu: Route, aktiver Reiter, offene Klappbereiche, Scrollposition und Fokus müssen erhalten bleiben. Die Serverseiten bestehen aus Blöcken (`ui/server-detail.js`), die nur neu entstehen, wenn sich ihre Daten ändern; ungesendete Auswahlen, Hinweise an Schaltflächen und offene Klappbereiche liegen in Maps außerhalb des DOM; ein offener Dialog pausiert die Aktualisierung (`ctx.editing`).
- `agent.html` nutzt dasselbe Stylesheet; ihre Klassen (`.panel`, `.setup-wizard`, `.steps`, `.actions`, `.muted`, `.error`, `.badge`, `.check-label`, `header`, `.brand`) müssen weiter gut aussehen.
- Vorschau mit Testdaten: `scripts/ui_preview/` (siehe README dort).
