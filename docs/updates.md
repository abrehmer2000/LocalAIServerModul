# Update-Prüfung und Release-Signatur

Die Zentrale kann prüfen, ob eine neuere Version veröffentlicht wurde. Sie **installiert nichts**; das Dashboard zeigt nur den Hinweis „Version X verfügbar“ mit Links zu den Paketen (MSI, pkg, deb) und den Versionshinweisen.

## Was passiert

- Höchstens einmal pro 24 Stunden (und auf Knopfdruck „Jetzt prüfen“) lädt die Zentrale `manifest.json` und `manifest.json.sig` per HTTPS. Es werden keine weiteren Daten gesendet; ein Fehler (offline, falsche Signatur) erscheint nur als kleine Notiz im Panel „Updates“.
- Das Manifest wird mit einem Ed25519-Schlüssel signiert. Der öffentliche Schlüssel ist beim Bau einkompiliert. Ohne ihn (oder ohne Manifest-URL) zeigt das Dashboard „Update-Prüfung nicht eingerichtet“.
- Administratoren können die Prüfung im Panel „Updates“ ausschalten.
- Weichen Agent und Zentrale in der Version ab, markiert die Serverliste den Agenten („Agent-Version 1.2.0 ≠ Zentrale 1.3.0 – bitte aktualisieren“).

## Schlüssel erzeugen (einmalig, Besitzer des Repositories)

```sh
go run ./cmd/ki-basis-sign keygen
```

- `PRIVATE` als GitHub-Secret `UPDATE_SIGNING_KEY` speichern (nie einchecken).
- `PUBLIC` als Repository-Variable `UPDATE_PUBLIC_KEY` speichern; `release.yml` kompiliert sie per `-ldflags` ein.

Ohne Secret baut `release.yml` weiter, veröffentlicht aber kein Manifest. Ohne Variable bleibt die Prüfung in den Paketen abgeschaltet.

## Manuell signieren

```sh
UPDATE_SIGNING_KEY=<privater Schlüssel> go run ./cmd/ki-basis-sign sign manifest.json   # schreibt manifest.json.sig
```

## Manifest-Format

```json
{
  "version": "1.3.0",
  "published": "2026-12-05",
  "notes_url": "https://github.com/OWNER/REPO/releases/tag/v1.3.0",
  "assets": {
    "windows-msi": {"url": "https://…/KI-Basis-1.3.0-windows-amd64.msi", "sha256": "…"},
    "macos-pkg": {"url": "…", "sha256": "…"},
    "linux-amd64-deb": {"url": "…", "sha256": "…"},
    "linux-arm64-deb": {"url": "…", "sha256": "…"}
  }
}
```

Alle Links müssen `https` sein. Die URL der Prüfung kann über `POST /admin/settings/update` (`{"enabled":true,"url":"https://…"}`) überschrieben werden; leer = einkompilierter Standard (`releases/latest/download/manifest.json` des Repositories).
