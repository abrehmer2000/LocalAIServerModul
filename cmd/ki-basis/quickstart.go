package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"localaiserver/internal/audit"
	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/control"
	"localaiserver/internal/gateway"
	"localaiserver/internal/pki"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func localConfiguration(dir string, port int) (config.Config, string, error) {
	var c config.Config
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return c, "", err
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return c, "", err
	}
	// Existing configuration is authoritative: never resurrect a rotated or revoked key.
	configPath := filepath.Join(absolute, "config.json")
	if _, e := os.Stat(configPath); e == nil {
		existing, e := config.Load(configPath)
		if e != nil {
			return c, "", e
		}
		warnLegacyQuickstartLimits(existing)
		for _, name := range []string{"admin-access.json", "access.json", "new-api-key.json"} {
			var access struct {
				Key string `json:"key"`
			}
			if raw, e := os.ReadFile(filepath.Join(absolute, name)); e == nil && json.Unmarshal(raw, &access) == nil {
				hash := sha256.Sum256([]byte(access.Key))
				for _, k := range existing.Keys {
					if k.SHA256 == hex.EncodeToString(hash[:]) {
						return existing, access.Key, nil
					}
				}
			}
		}
		return existing, "", nil
	} else if !os.IsNotExist(e) {
		return c, "", e
	}
	pkiDir := filepath.Join(absolute, "pki")
	if _, err = os.Stat(pkiDir); os.IsNotExist(err) {
		if err = pki.Init(pkiDir, "127.0.0.1"); err != nil {
			return c, "", err
		}
	} else if err != nil {
		return c, "", err
	}
	accessFile := filepath.Join(absolute, "access.json")
	var access struct {
		Key string `json:"key"`
	}
	data, err := os.ReadFile(accessFile)
	if os.IsNotExist(err) {
		var b [32]byte
		if _, err = rand.Read(b[:]); err != nil {
			return c, "", err
		}
		access.Key = "kb_" + hex.EncodeToString(b[:])
		data, _ = json.Marshal(access)
		f, err := os.OpenFile(accessFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return c, "", err
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			return c, "", writeErr
		}
		if closeErr != nil {
			return c, "", closeErr
		}
	} else if err != nil {
		return c, "", err
	} else {
		if err = json.Unmarshal(data, &access); err != nil || len(access.Key) != 67 {
			return c, "", errors.New("invalid local access file")
		}
	}
	h := sha256.Sum256([]byte(access.Key))
	c = config.Config{Listen: net.JoinHostPort("127.0.0.1", fmt.Sprint(port)), Database: filepath.Join(absolute, "gateway.db"), TLSCert: filepath.Join(pkiDir, "gateway.crt"), TLSKey: filepath.Join(pkiDir, "gateway.key"), ControlCACert: filepath.Join(pkiDir, "ca.crt"), ControlCAKey: filepath.Join(pkiDir, "ca.key"), Keys: []config.Key{{ID: "local-preview", Admin: true, SHA256: hex.EncodeToString(h[:])}}, Nodes: []config.Node{}}
	// Limits stay 0 in the written file so config.Load applies the current defaults on every
	// start (future default changes reach this installation); validate the defaulted copy.
	configData, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return c, "", err
	}
	c.ApplyDefaults()
	if err = c.Validate(); err != nil {
		return c, "", err
	}
	if err = os.WriteFile(filepath.Join(absolute, "config.json"), configData, 0600); err != nil {
		return c, "", err
	}
	return c, access.Key, nil
}

// loadQuickstartCatalog loads catalog.local.json (default: inside dir, like config.json for serve).
func loadQuickstartCatalog(dir, path string) error {
	if path == "" {
		path = filepath.Join(dir, "catalog.local.json")
	}
	if err := catalog.LoadLocal(path); err != nil {
		return fmt.Errorf("model catalog invalid (fix or remove the file): %w", err)
	}
	return nil
}

func quickstartCommand(args []string) error {
	flags := flag.NewFlagSet("quickstart", flag.ContinueOnError)
	dir := flags.String("dir", "data/local-preview", "private local state")
	port := flags.Int("port", 3000, "browser port")
	backendPort := flags.Int("gateway-port", 8443, "local gateway TLS port")
	launch := flags.Bool("open-browser", false, "open local browser")
	catalogPath := flags.String("catalog", "", "optional local model catalog (default: catalog.local.json in --dir; missing file is fine)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *port < 1 || *port > 65535 || *backendPort < 1 || *backendPort > 65535 || *port == *backendPort {
		return errors.New("two distinct valid ports required")
	}
	if err := loadQuickstartCatalog(*dir, *catalogPath); err != nil {
		return err
	}
	c, key, err := localConfiguration(*dir, *backendPort)
	if err != nil {
		return err
	}
	store, err := audit.Open(c.Database)
	if err != nil {
		return err
	}
	defer store.Close()
	g, err := gateway.New(c, store)
	if err != nil {
		return err
	}
	defer g.Close()
	controller, err := control.New(c, store, g.Pool())
	if err != nil {
		return err
	}
	defer controller.Close()
	mux := http.NewServeMux()
	mux.Handle("/internal/", controller.Handler())
	mux.Handle("GET /admin/metrics", g.Admin(g.MetricsHandler()))
	mux.Handle("/admin/", g.Admin(controller.AdminHandler()))
	mux.Handle("/", g.Handler())
	backend := &http.Server{Handler: mux, TLSConfig: controller.TLSConfig(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	preview, err := browserHandler("https://"+c.Listen, c.ControlCACert, true)
	if err != nil {
		return err
	}
	// WriteTimeout must outlast queue wait + request timeout, else queued requests are cut off.
	frontend := &http.Server{Handler: preview, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: time.Duration(c.QueueWaitSeconds+c.TimeoutSeconds+15) * time.Second, IdleTimeout: 30 * time.Second}
	backendListener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	defer backendListener.Close()
	browserAddress := net.JoinHostPort("127.0.0.1", fmt.Sprint(*port))
	frontListener, err := net.Listen("tcp", browserAddress)
	if err != nil {
		return err
	}
	defer frontListener.Close()
	if err = store.Append(context.Background(), audit.Event{Type: "gateway.started", Outcome: "local_preview"}); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go controller.Monitor(ctx)
	results := make(chan error, 2)
	go func() { results <- backend.ServeTLS(backendListener, c.TLSCert, c.TLSKey) }()
	go func() { results <- frontend.Serve(frontListener) }()
	address := "http://" + browserAddress
	// This is an explicit local setup screen, equivalent to keygen, not a service log.
	if key == "" {
		key = "Bestehende Zugangsdaten verwenden (kein Schlüssel ausgegeben)."
	}
	fmt.Fprintf(os.Stdout, "\nKI-Basis lokale Vorschau\n\nBrowser: %s\nAPI-Key: %s\nBenutzer-ID: local-preview\n\nKeine Modellgewichte erforderlich. Beenden mit Ctrl+C.\n\n", address, key)
	if *launch {
		browserURL := address
		if strings.HasPrefix(key, "kb_") {
			login, _ := json.Marshal(map[string]string{"key": key, "user": "local-preview"})
			browserURL += "/#access=" + base64.RawURLEncoding.EncodeToString(login)
		}
		openBrowser(browserURL)
	}
	var result error
	select {
	case result = <-results:
	case <-ctx.Done():
	}
	// Same sequence as serve: refuse new work, drain, audit gateway.stopped; only then stop
	// the browser frontend. The deferred store/controller closes run after this returns.
	_, stopErr := g.Stop(backend, drainTimeout(c), stopGrace)
	fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer fcancel()
	if frontend.Shutdown(fctx) != nil {
		_ = frontend.Close()
	}
	if result == nil || errors.Is(result, http.ErrServerClosed) {
		return stopErr
	}
	return result
}

// warnLegacyQuickstartLimits flags configs written by older quickstart versions, which
// pinned limits too small for Claude Code. The operator's file is never changed silently.
func warnLegacyQuickstartLimits(c config.Config) {
	if c.TimeoutSeconds == 180 && c.MaxBodyBytes == 1<<20 && c.MaxOutputTokens == 2048 {
		slog.Warn("config.json enthält die alten Quickstart-Limits (timeout_seconds 180, max_body_bytes 1048576, max_output_tokens 2048); Claude-Code-Anfragen können scheitern. Setzen Sie die drei Felder auf 0 (Standard 900 / 8 MiB / 32768). / Old quickstart limits found; set the three fields to 0 to use the current defaults.")
	}
}
