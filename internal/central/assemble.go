package central

import (
	"context"
	"crypto/tls"
	"fmt"
	"localaiserver/internal/buildinfo"
	"localaiserver/internal/config"
	"localaiserver/internal/control"
	"localaiserver/internal/gateway"
	"localaiserver/internal/pki"
	"localaiserver/internal/store"
	"localaiserver/internal/update"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// central holds the assembled services of one Zentrale.
type central struct {
	cfg     config.Config
	store   *store.Store
	gw      *gateway.Gateway
	ctl     *control.Service // nil without a control CA (plain gateway)
	handler http.Handler

	managed   bool                            // managed mode: the Zentrale owns its directory and may change its own network exposure
	certs     atomic.Pointer[tls.Certificate] // API certificate, swapped on reissue
	api       *apiRunner
	uiHandler atomic.Pointer[http.Handler]
	netMu     sync.Mutex // serializes network setting changes
	agentLink *localAgentLink
	updater   *update.Checker

	// Optional HTTP listener for Ollama tools without header and CA support; off by default.
	ollamaApply  sync.Mutex // makes applyOllama (read previous, start, persist) atomic; taken before ollamaMu
	ollamaMu     sync.Mutex
	ollamaSrv    *http.Server
	ollamaLn     net.Listener
	ollamaErr    string // code of the last failed start; empty while the listener runs or is off
	ollamaPolicy atomic.Pointer[ollamaPolicy]
	ollamaPort   int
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
	c := &central{cfg: cfg, store: st, gw: g, handler: g.Handler(), agentLink: newLocalAgentLink(),
		updater: update.NewChecker(buildinfo.Version, buildinfo.UpdateKey)}
	if cfg.ControlCACert != "" && cfg.TLSCert != "" && filepath.Dir(cfg.ControlCACert) == filepath.Dir(cfg.TLSCert) {
		if err = pki.Recover(filepath.Dir(cfg.ControlCACert)); err != nil {
			g.Close()
			return nil, fmt.Errorf("recover installation PKI: %w", err)
		}
		if _, err = pki.MigrateEd25519(filepath.Dir(cfg.ControlCACert)); err != nil {
			g.Close()
			return nil, fmt.Errorf("migrate installation CA: %w", err)
		}
	}
	if cfg.TLSCert != "" {
		pair, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			g.Close()
			return nil, fmt.Errorf("load gateway certificate: %w", err)
		}
		c.certs.Store(&pair)
	}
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
	c.registerUpdateRoutes(admin)
	c.registerLocalAgentRoutes(admin)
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
