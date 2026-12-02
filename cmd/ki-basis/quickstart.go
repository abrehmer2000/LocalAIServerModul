package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"localaiserver/internal/central"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return central.Run(ctx, central.Options{
		Dir:         *dir,
		CatalogPath: *catalogPath,
		APIPort:     *backendPort,
		UIPort:      *port,
		UI:          true,
		OnReady:     func(uiURL, key string) { announce(uiURL, key, *launch) },
	})
}

// announce prints the local setup screen, equivalent to keygen, not a service log.
func announce(address, key string, launch bool) {
	shown := key
	if shown == "" {
		shown = "Bestehende Zugangsdaten verwenden (kein Schlüssel ausgegeben)."
	}
	fmt.Fprintf(os.Stdout, "\nKI-Basis lokale Vorschau\n\nBrowser: %s\nAPI-Key: %s\nBenutzer-ID: local-preview\n\nKeine Modellgewichte "+
		"erforderlich. Beenden mit Ctrl+C.\n\n", address, shown)
	if !launch {
		return
	}
	browserURL := address
	if strings.HasPrefix(key, "kb_") {
		login, _ := json.Marshal(map[string]string{"key": key, "user": "local-preview"})
		browserURL += "/#access=" + base64.RawURLEncoding.EncodeToString(login)
	}
	openBrowser(browserURL)
}
