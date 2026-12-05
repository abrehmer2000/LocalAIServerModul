package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
	"localaiserver/internal/runtimes"
)

type setupCheck struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Message string `json:"message"`
}
type setupInspection struct {
	Checks []setupCheck `json:"checks"`
	Ready  bool         `json:"ready"`
	OS     string       `json:"os"`
	Arch   string       `json:"arch"`
	CPUs   int          `json:"cpus"`
}

// resolveSettings shares defaults between inspection and enrollment; empty fields
// never erase detected defaults. No directory or executable is created by a probe.
func resolveSettings(next, defaults agentSettings) agentSettings {
	if next.Binary == "" {
		next.Binary = defaults.Binary
	}
	if next.Engine == "" {
		next.Engine = defaults.Engine
	}
	if next.Models == "" {
		next.Models = defaults.Models
	}
	return next
}

// minDefaultModelBytes is the free space needed to download the default model.
const minDefaultModelBytes = 14700000000

func (o *setupInspection) add(id, state, message string) {
	o.Checks = append(o.Checks, setupCheck{id, state, message})
	if state == "error" {
		o.Ready = false
	}
}

func inspectSetup(ctx context.Context, settings agentSettings, bundle *control.Bundle, registered bool) setupInspection {
	out := setupInspection{Ready: true, OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
	out.add("system", "ok", runtime.GOOS+" / "+runtime.GOARCH)
	out.checkRuntime(ctx, settings)
	out.checkPort(settings, registered)
	out.checkStorage(settings)
	if validateExistingModel(settings.ExistingModel) != nil {
		out.add("model", "error", "Die vorhandene Modelldatei wurde nicht gefunden.")
	} else if settings.ExistingModel != "" && !hasGGUFMagic(settings.ExistingModel) {
		out.add("model", "error", "Die ausgewählte Datei ist keine GGUF-Modelldatei.")
	}
	if _, e := os.Stat("/.dockerenv"); e == nil {
		out.add("persistence", "warning", "Container erkannt: Vor dem Abschalten dauerhaften Speicher oder eine Sicherung vorsehen.")
	}
	if bundle != nil {
		out.checkConnection(ctx, bundle)
	}
	return out
}

func (o *setupInspection) checkRuntime(ctx context.Context, settings agentSettings) {
	if settings.Binary == "" {
		o.checkAutoRuntime(runtime.GOOS, runtime.GOARCH)
		return
	}
	if !filepath.IsAbs(settings.Binary) {
		o.add("runtime", "error", "Keine Laufzeit gefunden. llama.cpp-Paket importieren oder unter Erweitert auswählen.")
		return
	}
	info, e := os.Stat(settings.Binary)
	if e != nil || !info.Mode().IsRegular() {
		o.add("runtime", "error", "Die ausgewählte Laufzeit ist nicht vorhanden.")
		return
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(c, settings.Binary, "--version")
	command.Env = agent.RuntimeEnvironment(settings.Binary)
	// Version probes never expose raw runtime output in the setup API.
	if command.Run() != nil {
		o.add("runtime", "error", "Die Laufzeit startet nicht. Paket für Betriebssystem, Architektur und Treiber prüfen.")
		return
	}
	o.add("runtime", "ok", "llama-server kann gestartet werden.")
}

// checkAutoRuntime accepts a missing runtime when a pinned build exists for the platform: the first model start downloads it.
func (o *setupInspection) checkAutoRuntime(goos, goarch string) {
	entry, err := runtimes.Select(goos, goarch, "", "")
	if err != nil {
		o.add("runtime", "error", "Keine Laufzeit gefunden. llama.cpp-Paket importieren oder unter Erweitert auswählen.")
		return
	}
	o.add("runtime", "warning", fmt.Sprintf(
		"Wird beim ersten Modellstart automatisch geladen (llama.cpp %s, ~%d MB).", entry.Version, (entry.Size+500000)/1000000))
}

func (o *setupInspection) checkPort(settings agentSettings, registered bool) {
	if agent.ValidateEngineURL(settings.Engine) != nil {
		o.add("port", "error", "Die lokale Modelladresse muss eine HTTP-Loopback-Adresse sein.")
		return
	}
	if registered {
		o.add("port", "ok", "Adresse des angemeldeten Modellservers übernommen.")
		return
	}
	u, _ := url.Parse(settings.Engine)
	address := u.Host
	if u.Port() == "" {
		address = net.JoinHostPort(u.Hostname(), "80")
	}
	listener, e := net.Listen("tcp", address)
	if e != nil {
		o.add("port", "error", "Der Modellserver-Port ist belegt. Unter Erweitert eine freie Adresse wählen.")
		return
	}
	listener.Close()
	o.add("port", "ok", "Modellserver-Port ist frei.")
}

func (o *setupInspection) checkStorage(settings agentSettings) {
	if !filepath.IsAbs(settings.Models) {
		o.add("storage", "error", "Ein absoluter Speicherpfad ist erforderlich.")
		return
	}
	// Probe the nearest existing ancestor: the directory itself may not exist yet.
	parent := settings.Models
	for {
		info, e := os.Stat(parent)
		if e == nil {
			o.checkStorageParent(settings, parent, info)
			return
		}
		if !os.IsNotExist(e) || filepath.Dir(parent) == parent {
			o.add("storage", "error", "Speicherverzeichnis ist nicht zugänglich.")
			return
		}
		parent = filepath.Dir(parent)
	}
}

func (o *setupInspection) checkStorageParent(settings agentSettings, parent string, info os.FileInfo) {
	if !info.IsDir() {
		o.add("storage", "error", "Der Speicherpfad führt durch eine Datei.")
		return
	}
	o.add("storage", "ok", "Speicherverzeichnis: "+settings.Models)
	gpu, vram, free := agent.HostResources(parent)
	if gpu != "" {
		o.add("gpu", "ok",
			fmt.Sprintf("Erkannt: %s (%.1f GB VRAM). Beschleunigung wird erst beim Modellstart bestätigt.", gpu, float64(vram)/1e9))
		o.checkVulkan(runtime.GOOS, hostVulkanProbe())
	} else {
		o.add("gpu", "warning", "Keine NVIDIA-GPU erkannt. CPU-Betrieb oder eine andere passende llama.cpp-Laufzeit verwenden.")
	}
	if free > 0 {
		o.checkFreeSpace(settings, free)
	}
	probe, e := os.CreateTemp(parent, ".ki-write-check-")
	if e != nil {
		o.add("writable", "error", "Das Speicherverzeichnis ist nicht beschreibbar.")
		return
	}
	probe.Close()
	os.Remove(probe.Name())
}

func (o *setupInspection) checkFreeSpace(settings agentSettings, free uint64) {
	if settings.ExistingModel == "" && free < minDefaultModelBytes {
		o.add("space", "error",
			fmt.Sprintf("Nur %.1f GB frei. Für das Standardmodell mindestens etwa 14,7 GB Speicher bereitstellen.", float64(free)/1e9))
		return
	}
	o.add("space", "ok", fmt.Sprintf("%.1f GB freier Speicher.", float64(free)/1e9))
}

// validGatewayURL requires a bare https origin whose certificate chains to the bundle CA.
func validGatewayURL(bundle *control.Bundle) (*url.URL, *x509.CertPool, bool) {
	u, e := url.Parse(bundle.Gateway)
	roots := x509.NewCertPool()
	ok := e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		u.RawQuery == "" && u.Fragment == "" && u.Path == ""
	return u, roots, ok && roots.AppendCertsFromPEM([]byte(bundle.CA))
}

func (o *setupInspection) checkConnection(ctx context.Context, bundle *control.Bundle) {
	expiry, e := time.Parse(time.RFC3339, bundle.Expires)
	if bundle.Version != 1 || e != nil || !time.Now().Before(expiry) {
		o.add("connection", "error", "Die Verbindungsdatei ist ungültig oder abgelaufen. In der Zentrale neu erstellen.")
		return
	}
	u, roots, ok := validGatewayURL(bundle)
	if !ok {
		o.add("connection", "error", "Gateway-Adresse oder Zertifikat ungültig.")
		return
	}
	o.probeGateway(ctx, bundle.Gateway, roots)
	if o.Ready {
		o.checkJoinToken(ctx, bundle, roots)
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback() {
		o.add("network", "warning",
			"Diese Adresse gilt auf dem Agent-Rechner. Bei getrennten Rechnern ist dafür ein bestehender Tunnel erforderlich.")
	}
}

func (o *setupInspection) probeGateway(ctx context.Context, gateway string, roots *x509.CertPool) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tr := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}
	defer tr.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(c, "GET", gateway+"/healthz", nil)
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, e := client.Do(req)
	if e != nil {
		o.add("connection", "error", "Zentrale nicht sicher erreichbar. Adresse, Zertifikat und Netzwerkzugang prüfen.")
		return
	}
	defer res.Body.Close()
	var health struct {
		Status string `json:"status"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&health) != nil || health.Status != "ok" {
		o.add("connection", "error", "Die Adresse antwortet nicht als KI-Basis-Gateway.")
		return
	}
	o.add("connection", "ok", "Zentrale erreichbar; Zertifikat geprüft.")
}
