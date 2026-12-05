# GPU-Validierung (echte Hardware)

Ohne GPU nicht prüfbar: ob Vulkan/CUDA wirklich beschleunigt, die Tokens pro Sekunde, die VRAM-Aufteilung und ob der Treiber im Dienstkonto sichtbar ist. `go test` deckt nur Erkennung, Meldungen und Audit-Felder mit Attrappen ab.

## Checkliste (kopierbar)

```
Rechner: ______  GPU: ______  Treiber: ______  OS: ______  KI-Basis-Version: ______
[ ] Linux: libvulkan.so.1 und /usr/share/vulkan/icd.d/nvidia_icd.json vorhanden (`vulkaninfo --summary` nennt die GPU)
[ ] Einrichtung, Schritt Prüfung: Vulkan-Meldung fehlt oder nennt das richtige Paket; GPU-Zeile zeigt Name und VRAM
[ ] Agent-Log nach Modellstart: Backend vulkan (Linux) bzw. cuda (Windows), Modell-Layer auf der GPU
[ ] `nvidia-smi` zeigt llama-server mit VRAM-Belegung während einer Anfrage
[ ] CPU:  validation/gpu/run.sh cpu <URL> <Modell> [Schlüssel]   (Ausführung „CPU“ im Dashboard)
[ ] GPU:  validation/gpu/run.sh gpu <URL> <Modell> [Schlüssel]   (Ausführung „Auto“)
[ ] validation/gpu/run.sh compare -> Tabelle ins PR; GPU deutlich schneller als CPU
[ ] Audit-Export: inference.accepted nennt model_commit und model_sha256 der gepinnten Datei
[ ] Dienstbetrieb (systemd/Windows-Dienst): gleiche Messung, Treiber im Dienstkonto sichtbar
Ergebnis (Tokens/s cpu / gpu): ______ / ______   Auffälligkeiten: ______
```

## Hinweise

- Linux-NVIDIA läuft über Vulkan, weil llama.cpp keine fertigen Linux-CUDA-Archive liefert; eigene CUDA-Builds sind per Import möglich.
- `run.sh` braucht `curl`, `jq`, `bc` und schreibt `results.csv` neben das Skript. Die erste Anfrage (Aufwärmen) zählt nicht.
- Ergebnis bitte in `BETRIEB.md` (Abschnitt GPU) übernehmen.
