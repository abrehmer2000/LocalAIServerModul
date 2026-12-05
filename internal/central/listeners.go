package central

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"localaiserver/internal/config"
	"localaiserver/internal/store"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	uiShutdownTimeout = 5 * time.Second
	// rebindDrain bounds how long connections of a replaced API listener may finish.
	rebindDrain = 30 * time.Second
)

// errPortInUse reports that the requested API address could not be bound.
var errPortInUse = errors.New("api address already in use")

// serve binds the listeners, audits gateway.started, then blocks. Binding comes first so a busy
// port never leaves a started event without its stopped counterpart.
func (c *central) serve(ctx context.Context, o Options, adminKey, outcome string) error {
	c.api = newAPIRunner(c, o)
	if err := c.api.bind(c.cfg.Listen); err != nil {
		return err
	}
	defer c.api.close()
	defer c.stopOllama()
	if err := c.startOllama(c.loadOllama(ctx)); err != nil {
		slog.Warn("ollama access listener not started", "error", err)
	}
	var ui *http.Server
	var uiLn net.Listener
	var err error
	if o.UI {
		if ui, uiLn, err = c.uiServer(o); err != nil {
			return err
		}
		defer uiLn.Close()
	}
	// The listener already accepts connections, so a stop signal can arrive now; the start
	// event must still be written so the shutdown below can pair it with gateway.stopped.
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	err = c.store.Append(auditCtx, store.Event{Type: "gateway.started", Outcome: outcome})
	cancel()
	if err != nil {
		return fmt.Errorf("central: audit gateway.started: %w", err)
	}
	slog.Info("gateway listening", "address", c.api.address())
	if c.ctl != nil {
		go c.ctl.Monitor(ctx)
		go c.renewCertificateLoop(ctx)
	}
	if ui != nil {
		go func() { c.api.results <- ui.Serve(uiLn) }()
		if o.OnReady != nil {
			o.OnReady("http://"+uiLn.Addr().String(), adminKey)
		}
	}
	var result error
	select {
	case result = <-c.api.results:
	case <-ctx.Done():
	}
	return c.shutdown(c.api.current(), ui, result)
}

// apiRunner owns the API listener so the address can change at runtime.
type apiRunner struct {
	c       *central
	opts    Options
	results chan error // listener failures; also receives the UI server's result
	mu      sync.Mutex
	srv     *http.Server
	ln      net.Listener
	addr    string
}

func newAPIRunner(c *central, o Options) *apiRunner {
	return &apiRunner{c: c, opts: o, results: make(chan error, 2)}
}

func (r *apiRunner) bind(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.start(ln, addr)
	return nil
}

// start serves on ln; r.mu must be held.
func (r *apiRunner) start(ln net.Listener, addr string) {
	s := r.c.apiServer(r.opts, addr)
	r.srv, r.ln, r.addr = s, ln, addr
	go func() {
		err := r.c.serveAPI(s, ln)
		r.mu.Lock()
		stale := r.srv != s
		r.mu.Unlock()
		if !stale && !errors.Is(err, http.ErrServerClosed) {
			r.results <- err
		}
	}()
}

func (r *apiRunner) current() *http.Server {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.srv
}

func (r *apiRunner) address() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addr
}

func (r *apiRunner) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.ln.Close()
}

// rebind moves the API to addr. The old listener is closed first (the port may be the same), its
// open connections drain in the background; if addr is taken the old address is bound again.
func (r *apiRunner) rebind(addr string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if addr == r.addr {
		return nil
	}
	old, oldAddr := r.srv, r.addr
	_ = r.ln.Close()
	ln, err := net.Listen("tcp", addr)
	target := addr
	if err != nil {
		target = oldAddr
		if ln, err = net.Listen("tcp", oldAddr); err != nil {
			r.results <- fmt.Errorf("rebind api listener: %w", err)
			return errPortInUse
		}
	}
	r.start(ln, target)
	go drain(old)
	if target != addr {
		return errPortInUse
	}
	return nil
}

func drain(s *http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), rebindDrain)
	defer cancel()
	if s.Shutdown(ctx) != nil {
		_ = s.Close()
	}
}

func (c *central) apiServer(o Options, addr string) *http.Server {
	idle := 60 * time.Second
	if o.Dir != "" {
		idle = 30 * time.Second
	}
	s := &http.Server{
		Addr:              addr,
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
	// The certificate is looked up per handshake so a reissue needs no restart.
	s.TLSConfig.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return c.certs.Load(), nil }
	return s
}

func (c *central) serveAPI(s *http.Server, ln net.Listener) error {
	if c.certs.Load() != nil {
		return s.ServeTLS(ln, "", "")
	}
	return s.Serve(ln)
}

// backendFor is the address the dashboard proxy dials: a wildcard or LAN bind is reached via loopback.
func backendFor(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || config.IsLoopback(host) {
		return addr
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// refreshUIBackend points the dashboard proxy at the API listener's current address.
func (c *central) refreshUIBackend(addr string) error {
	h, err := BrowserHandler("https://"+backendFor(addr), c.cfg.ControlCACert, true)
	if err != nil {
		return err
	}
	c.uiHandler.Store(&h)
	return nil
}

// uiServer serves the dashboard on loopback only and forwards management calls to the API listener.
func (c *central) uiServer(o Options) (*http.Server, net.Listener, error) {
	if err := c.refreshUIBackend(c.api.address()); err != nil {
		return nil, nil, err
	}
	// WriteTimeout must outlast queue wait + request timeout, else queued requests are cut off.
	wait := time.Duration(c.cfg.QueueWaitSeconds+c.cfg.TimeoutSeconds+15) * time.Second
	s := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*c.uiHandler.Load()).ServeHTTP(w, r) }),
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
