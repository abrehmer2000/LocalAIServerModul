package central

import (
	"context"
	"fmt"
	"localaiserver/internal/config"
	"localaiserver/internal/control"
	"localaiserver/internal/gateway"
	"localaiserver/internal/store"
	"net/http"
)

// central holds the assembled services of one Zentrale.
type central struct {
	cfg     config.Config
	store   *store.Store
	gw      *gateway.Gateway
	ctl     *control.Service // nil without a control CA (plain gateway)
	handler http.Handler
}

// assemble builds the gateway, the control plane (only with a control CA) and the API mux.
func assemble(cfg config.Config, st *store.Store) (*central, error) {
	g, err := gateway.New(cfg, st)
	if err != nil {
		return nil, fmt.Errorf("new gateway: %w", err)
	}
	if err = loadKeyRing(context.Background(), cfg, st, g.Keys()); err != nil {
		g.Close()
		return nil, fmt.Errorf("load key ring: %w", err)
	}
	c := &central{cfg: cfg, store: st, gw: g, handler: g.Handler()}
	if cfg.ControlCACert == "" {
		return c, nil
	}
	if c.ctl, err = control.New(cfg, st, g.Pool()); err != nil {
		g.Close()
		return nil, fmt.Errorf("new control service: %w", err)
	}
	c.ctl.SetKeyRing(g.Keys())
	c.handler = c.apiMux()
	return c, nil
}

func (c *central) apiMux() http.Handler {
	admin := http.NewServeMux()
	admin.Handle("/", c.ctl.AdminHandler())
	c.registerSettingsRoutes(admin)
	mux := http.NewServeMux()
	mux.Handle("/internal/", c.ctl.Handler())
	mux.Handle("GET /admin/metrics", c.gw.Admin(c.gw.MetricsHandler()))
	mux.Handle("/admin/", c.gw.Admin(admin))
	mux.Handle("/", c.gw.Handler())
	return mux
}

// close releases the control plane before the gateway; the caller closes the store last.
func (c *central) close() {
	if c.ctl != nil {
		c.ctl.Close()
	}
	c.gw.Close()
}
