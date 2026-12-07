# Abnahme auf echten Rechnern

Die CI prüft auf Linux, macOS und Windows automatisch:

- Download, Installation, Aktualisierung, beide Rollen und Deinstallation,
- echte Downloads und eine echte Agent-Anmeldung,
- dass danach nichts mehr läuft oder zurückbleibt.

Eine CI-Maschine hat aber weder Bildschirm noch Grafikkarte und meldet sich
nie neu an. Diese Liste deckt genau das ab, was nur ein Mensch auf echter
Hardware prüfen kann.

**So gehst du vor:** Jeden Punkt einmal je System durchführen und das
Ergebnis eintragen. Am besten führt die Abnahme eine zweite Person ohne
mündliche Hilfe durch, nur mit [README.md](../README.md). Das entspricht dem
Abnahmekriterium im [Produktionsplan](../../PRODUCTION-PLAN.md).

## Testumgebungen

| | System | Hardware | Prüfer | Datum |
|---|---|---|---|---|
| A | macOS (Apple Silicon) | | | |
| B | Windows 11 | ohne NVIDIA | | |
| C | Windows 11 | mit NVIDIA | | |
| D | Ubuntu Desktop LTS | | | |

## 1. Erster Start

| # | Schritt | Erwartet | A | B | C | D |
|---|---|---|---|---|---|---|
| 1.1 | ZIP über GitHub „Download ZIP“ laden und mit dem System entpacken | Ordner `installer` mit drei Startdateien | | | | |
| 1.2 | Startdatei doppelklicken | Die Sicherheitsabfrage aus der README; auf dem Mac eventuell zusätzlich „Terminal möchte auf Dateien im Ordner Downloads zugreifen“. Jede weitere Abfrage als Befund notieren | | | | |
| 1.3 | Abfrage bestätigen | Fortschrittsfenster und kurz darauf der Browser öffnen sich; nichts muss eingetippt werden | | | | |
| 1.4 | Windows: `.cmd` direkt aus der ZIP-Ansicht öffnen, ohne zu entpacken | Verständlicher Hinweis „Alle extrahieren“ | – | | | – |
| 1.5 | Mit einem Benutzerkonto installieren, dessen Name einen Umlaut enthält (z. B. „Jürgen“) | Installation läuft durch wie bei 2.2 | | | | |

## 2. Installation „Alles auf diesem Rechner“

| # | Schritt | Erwartet | A | B | C | D |
|---|---|---|---|---|---|---|
| 2.1 | Prüfergebnis lesen | Arbeitsspeicher, Speicher und Grafikkarte stimmen mit dem Rechner überein | | | | |
| 2.2 | „Jetzt installieren“ | Fortschritt mit MB-Anzeige; „KI-Basis ist installiert“ | | | | |
| 2.3 | KI-Laufzeit-Zeile | Mac: „Apple Metal“; NVIDIA: „NVIDIA CUDA“; sonst „Prozessor“ | | | | |
| 2.4 | „KI-Basis öffnen“ | Zentrale angemeldet, Server dieses Rechners „Verbunden“ | | | | |
| 2.5 | In der Zentrale das Modell laden, dann „API testen“ | Vollständige Antwort; bei NVIDIA/Metal deutlich schneller als auf dem Prozessor | | | | |
| 2.6 | Verknüpfung prüfen | Startmenü + Desktop (Windows), Programme + Spotlight (Mac), Anwendungsmenü (Linux) | | | | |

## 3. Betrieb

| # | Schritt | Erwartet | A | B | C | D |
|---|---|---|---|---|---|---|
| 3.1 | Browser schließen, KI-Basis über die Verknüpfung öffnen | Zentrale öffnet sich angemeldet, ohne zweites Programmfenster | | | | |
| 3.2 | Rechner neu starten und anmelden, dann KI-Basis öffnen | KI-Basis lief schon (Autostart); Server verbunden, Modell geladen | | | | |
| 3.3 | Zentrale-Prozess im Task-Manager bzw. in der Aktivitätsanzeige beenden | Nach wenigen Sekunden wieder erreichbar | | | | |
| 3.4 | Im Datenordner `logs/` öffnen | Logs vorhanden; kein API-Schlüssel darin | | | | |

## 4. Aktualisieren

| # | Schritt | Erwartet | A | B | C | D |
|---|---|---|---|---|---|---|
| 4.1 | Startdatei erneut öffnen | „Bereit zum Aktualisieren“, bisherige Rolle vorausgewählt | | | | |
| 4.2 | „Jetzt aktualisieren“ | Erfolg; Anmeldung, Schlüssel und Modell bleiben; Sicherung in `backups/` | | | | |
| 4.3 | Während der Aktualisierung die Internetverbindung trennen | „Aktualisierung nicht abgeschlossen“; vorherige Version läuft weiter | | | | |

## 5. Zweite Rolle „Mit einer bestehenden Zentrale verbinden“

Auf einem zweiten Rechner installieren und dabei diese Rolle wählen.

| # | Schritt | Erwartet | A | B | C | D |
|---|---|---|---|---|---|---|
| 5.1 | Installation | Schritte für Zentrale und Anmeldung „entfällt“; „KI-Basis ist installiert“ | | | | |
| 5.2 | „KI-Basis öffnen“ | Seite „Schritt für Schritt verbinden“ mit Auswahl der Verbindungsdatei | | | | |
| 5.3 | In der Zentrale von Rechner A „Server hinzufügen“, Datei hier wählen | Dieser Rechner erscheint in der Zentrale als verbunden | | | | |
| 5.4 | Rechner neu starten | Verbindung besteht ohne Zutun wieder | | | | |

## 6. Deinstallieren

| # | Schritt | Erwartet | A | B | C | D |
|---|---|---|---|---|---|---|
| 6.1 | Über den Systemweg aus der README deinstallieren, Daten behalten | KI-Basis beendet; Programme, Verknüpfungen, Autostart weg; Datenordner bleibt | | | | |
| 6.2 | Neu installieren | Bestehende Anmeldung und Schlüssel werden wieder verwendet | | | | |
| 6.3 | Deinstallieren mit „Auch meine Daten löschen“ | Datenordner weg; keine Prozesse; nach Neustart startet nichts | | | | |

## Befunde

| # | System | Beobachtung | Schwere | Behoben in |
|---|---|---|---|---|
| | | | | |
