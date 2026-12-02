package central

import (
	"context"
	"fmt"
	"log/slog"

	"localaiserver/internal/apikey"
	"localaiserver/internal/config"
	"localaiserver/internal/store"
)

// importConfigKeys moves the configuration keys into the database on the first start, so the
// GUI can rotate them; the same hashes keep existing clients working.
func importConfigKeys(ctx context.Context, cfg config.Config, st *store.Store) error {
	imported, err := st.ImportKeys(ctx, apikey.FromConfig(cfg.Keys), "system:import")
	if err != nil {
		return fmt.Errorf("import api keys: %w", err)
	}
	if imported {
		slog.Info("api keys imported", "count", len(cfg.Keys))
	}
	return nil
}

// loadKeyRing fills ring with config and database keys and keeps it current when a lookup
// fails, which covers keys that `admin-key` wrote while the gateway runs.
func loadKeyRing(ctx context.Context, cfg config.Config, st *store.Store, ring *apikey.Ring) error {
	build := func() ([]apikey.Record, error) {
		db, err := st.Keys(ctx)
		if err != nil {
			return nil, err
		}
		return apikey.Combine(apikey.FromConfig(cfg.Keys), db), nil
	}
	keys, err := build()
	if err != nil {
		return fmt.Errorf("load api keys: %w", err)
	}
	ring.Replace(keys)
	ring.SetReloader(func() []apikey.Record {
		fresh, err := build()
		if err != nil {
			return ring.Records()
		}
		return fresh
	})
	return nil
}
