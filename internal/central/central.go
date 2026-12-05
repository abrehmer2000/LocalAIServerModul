// Package central is the single composition root of the Zentrale (gateway plus control plane).
package central

import (
	"context"
	"fmt"
	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/store"
	"log/slog"
	"path/filepath"
	"strconv"
	"time"
)

// stopGrace is how long shutdown waits, after cutting off connections, for handlers to
// write their terminal audit events before the store is closed.
const stopGrace = 10 * time.Second

// maxDrain caps how long shutdown waits for running requests.
const maxDrain = 10 * time.Minute

// Options selects the mode and the listeners of one Zentrale. Managed mode (Dir set) keeps
// all state in Dir and creates it on first start; file mode (ConfigPath set) serves an
// operator-written configuration.
type Options struct {
	Dir         string
	ConfigPath  string
	CatalogPath string
	APIPort     int
	UIPort      int
	UI          bool
	OllamaPort  int // port of the optional Ollama access listener; 0 means 11434
	// OnReady runs once all listeners are up; adminKey is empty if no key can be shown.
	OnReady func(uiURL, adminKey string)
}

// Run starts the Zentrale and blocks until ctx is cancelled (graceful drain) or a listener fails.
func Run(ctx context.Context, o Options) error {
	cfg, adminKey, err := loadConfiguration(o)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return fmt.Errorf("central: open store: %w", err)
	}
	defer st.Close()
	recordUIPort(ctx, st, o)
	if o.Dir != "" {
		if err = importConfigKeys(ctx, cfg, st); err != nil {
			return fmt.Errorf("central: import config keys: %w", err)
		}
	}
	c, err := assemble(cfg, st)
	if err != nil {
		return fmt.Errorf("central: assemble: %w", err)
	}
	defer c.close()
	c.managed = o.Dir != ""
	c.ollamaPort = o.OllamaPort
	outcome := "configuration_loaded"
	if o.Dir != "" {
		outcome = "local_preview"
	}
	return c.serve(ctx, o, adminKey, outcome)
}

// recordUIPort publishes the dashboard port so `ki-basis open` finds it; best effort.
func recordUIPort(ctx context.Context, st *store.Store, o Options) {
	if o.Dir == "" || !o.UI {
		return
	}
	if err := st.SetSetting(ctx, "ui_port", strconv.Itoa(o.UIPort), ""); err != nil {
		slog.Warn("ui port not recorded", "error", err)
	}
}

// loadConfiguration loads the model catalog and the configuration of the selected mode.
func loadConfiguration(o Options) (config.Config, string, error) {
	if o.Dir != "" {
		if err := loadCatalog(o.Dir, o.CatalogPath); err != nil {
			return config.Config{}, "", err
		}
		cfg, key, err := localConfiguration(o.Dir, o.APIPort)
		if err == nil {
			// Precedence: network setting > config.json > --gateway-port flag.
			cfg.Listen = listenFromSetting(cfg)
		}
		return cfg, key, err
	}
	if err := loadCatalog(filepath.Dir(o.ConfigPath), o.CatalogPath); err != nil {
		return config.Config{}, "", err
	}
	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		return cfg, "", err
	}
	WarnLegacyLimits(cfg)
	return cfg, "", nil
}

// loadCatalog loads catalog.local.json (default: inside dir; a missing file is fine).
func loadCatalog(dir, path string) error {
	if path == "" {
		path = filepath.Join(dir, "catalog.local.json")
	}
	if err := catalog.LoadLocal(path); err != nil {
		return fmt.Errorf("model catalog invalid (fix or remove the file): %w", err)
	}
	return nil
}

// drainTimeout is the per-request timeout (running requests cannot outlive it) capped at maxDrain.
func drainTimeout(cfg config.Config) time.Duration { return min(cfg.Timeout(), maxDrain) }
