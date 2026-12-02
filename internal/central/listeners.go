package central

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"localaiserver/internal/store"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const uiShutdownTimeout = 5 * time.Second

// serve binds the listeners, audits gateway.started, then blocks. Binding comes first so a busy
// port never leaves a started event without its stopped counterpart.
func (c *central) serve(ctx context.Context, o Options, adminKey, outcome string) error {
	api, apiLn, err := c.apiServer(o)
	if err != nil {
		return err
	}
	defer apiLn.Close()
	var ui *http.Server
	var uiLn net.Listener
	if o.UI {
		if ui, uiLn, err = c.uiServer(o); err != nil {
			return err
		}
		defer uiLn.Close()
	}
	if err = c.store.Append(ctx, store.Event{Type: "gateway.started", Outcome: outcome}); err != nil {
		return fmt.Errorf("central: audit gateway.started: %w", err)
	}
	slog.Info("gateway listening", "address", apiLn.Addr().String())
	if c.ctl != nil {
		go c.ctl.Monitor(ctx)
	}
	results := make(chan error, 2)
	go func() { results <- c.serveAPI(api, apiLn) }()
	if ui != nil {
		go func() { results <- ui.Serve(uiLn) }()
		if o.OnReady != nil {
			o.OnReady("http://"+uiLn.Addr().String(), adminKey)
		}
	}
	var result error
	select {
	case result = <-results:
	case <-ctx.Done():
	}
	return c.shutdown(api, ui, result)
}

func (c *central) apiServer(o Options) (*http.Server, net.Listener, error) {
	idle := 60 * time.Second
	if o.Dir != "" {
		idle = 30 * time.Second
	}
	s := &http.Server{
		Addr:              c.cfg.Listen,
		Handler:           c.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       idle,
		MaxHeaderBytes:    16 << 10,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	if c.ctl != nil {
		s.TLSConfig = c.ctl.TLSConfig()
	}
	ln, err := net.Listen("tcp", c.cfg.Listen)
	return s, ln, err
}

func (c *central) serveAPI(s *http.Server, ln net.Listener) error {
	if c.cfg.TLSCert != "" {
		return s.ServeTLS(ln, c.cfg.TLSCert, c.cfg.TLSKey)
	}
	return s.Serve(ln)
}

// uiServer serves the dashboard on loopback and forwards management calls to the API listener.
func (c *central) uiServer(o Options) (*http.Server, net.Listener, error) {
	h, err := BrowserHandler("https://"+c.cfg.Listen, c.cfg.ControlCACert, true)
	if err != nil {
		return nil, nil, err
	}
	// WriteTimeout must outlast queue wait + request timeout, else queued requests are cut off.
	wait := time.Duration(c.cfg.QueueWaitSeconds+c.cfg.TimeoutSeconds+15) * time.Second
	s := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      wait,
		IdleTimeout:       30 * time.Second,
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(o.UIPort)))
	return s, ln, err
}

// shutdown refuses new work, drains, audits gateway.stopped; only then stops the UI. The
// deferred closes in Run happen after it returns.
func (c *central) shutdown(api, ui *http.Server, result error) error {
	_, stopErr := c.gw.Stop(api, drainTimeout(c.cfg), stopGrace)
	if ui != nil {
		ctx, cancel := context.WithTimeout(context.Background(), uiShutdownTimeout)
		defer cancel()
		if ui.Shutdown(ctx) != nil {
			_ = ui.Close()
		}
	}
	if result == nil || errors.Is(result, http.ErrServerClosed) {
		return stopErr
	}
	return result
}
