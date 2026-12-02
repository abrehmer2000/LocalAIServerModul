package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"localaiserver/internal/agent"
	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/control"
	"localaiserver/internal/pki"
	"localaiserver/internal/store"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func actor() string {
	u, err := user.Current()
	if err != nil {
		return "local-os:unknown"
	}
	return "local-os:" + u.Username
}
func deviceCommand(command string, args []string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	cfgPath := flags.String("config", "config.local.json", "gateway configuration")
	dir := flags.String("dir", "pki", "new PKI directory")
	host := flags.String("host", "127.0.0.1", "gateway certificate host/IP")
	id := flags.String("node-id", "", "unique device ID")
	address := flags.String("url", "", "HTTPS address of the agent, reachable from gateway")
	model := flags.String("model", catalog.DefaultAlias, "public model alias")
	upstream := flags.String("upstream-model", catalog.DefaultAlias, "engine model alias")
	revision := flags.String("revision", "", "model and engine revision")
	modelHash := flags.String("model-sha256", "", "model file SHA-256 for managed engine")
	connection := flags.String("connection", "direct", "agent connection mode: direct or outbound")
	capacity := flags.Int("capacity", 1, "maximum concurrent inference requests")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if command == "init-tls" {
		return pki.Init(*dir, *host)
	}
	c, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if c.ControlCACert == "" {
		return errors.New("control CA must be configured")
	}
	s, err := store.Open(c.Database)
	if err != nil {
		return err
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch command {
	case "join-token":
		if *connection == "outbound" && *address == "" {
			*address = "https://agent.invalid"
		}
		n := config.Node{
			Connection:    *connection,
			ID:            *id,
			URL:           *address,
			Model:         *model,
			UpstreamModel: *upstream,
			Revision:      *revision,
			Capacity:      *capacity,
			ModelSHA256:   *modelHash,
		}
		return issueJoinToken(ctx, s, c, n)
	case "node-list":
		devices, err := s.Devices(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(devices)
	case "node-revoke":
		return s.Revoke(ctx, *id, actor())
	}
	return errors.New("unknown device command")
}

// issueJoinToken validates n against the static config and stores a one-time join grant, printing the token once.
func issueJoinToken(ctx context.Context, s *store.Store, c config.Config, n config.Node) error {
	var err error
	if err = config.ValidateNode(n); err != nil {
		return err
	}
	u, _ := url.Parse(n.URL)
	if u.Scheme != "https" {
		return errors.New("agents require HTTPS even on loopback")
	}
	for _, other := range c.Nodes {
		if other.ID == n.ID || other.Model == n.Model && other.Revision != n.Revision {
			return errors.New("join grant conflicts with static configuration")
		}
	}
	var random [32]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	token := "jt_" + hex.EncodeToString(random[:])
	expiry := time.Now().Add(10 * time.Minute)
	if err = s.IssueJoin(ctx, control.TokenHash(token), n, expiry, actor()); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"token": token, "expires_at": expiry.UTC().Format(time.RFC3339), "node_id": n.ID})
}

func agentCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: ki-basis agent join|run")
	}
	flags := flag.NewFlagSet("agent "+args[0], flag.ContinueOnError)
	gateway := flags.String("gateway", "", "HTTPS gateway URL")
	ca := flags.String("ca", "", "installation CA public certificate")
	state := flags.String("state", "data/agent.json", "private persistent device identity")
	listen := flags.String("listen", "127.0.0.1:8091", "agent HTTPS listener")
	engine := flags.String("engine", "http://127.0.0.1:8081", "local engine origin")
	binary := flags.String("engine-binary", "", "optional llama-server executable to supervise")
	model := flags.String("model-file", "", "local GGUF model path")
	contextSize := flags.Int("context-size", 4096, "engine context size pro Slot (Gesamt-Kontext = Slots x Wert; mindestens 512, Claude "+
		"Code braucht >= 32768)")
	catalogPath := flags.String("catalog", "", "optional local model catalog; must match the gateway's (default: catalog.local.json next "+
		"to --state)")
	tokenStdin := flags.Bool("token-stdin", false, "read one-time join token from stdin")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *catalogPath == "" {
		*catalogPath = filepath.Join(filepath.Dir(*state), "catalog.local.json")
	}
	if err := catalog.LoadLocal(*catalogPath); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == "join" {
		if !*tokenStdin {
			return errors.New("--token-stdin required; tokens must not be placed in command arguments")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 256))
		if err != nil {
			return err
		}
		return agent.Join(ctx, *gateway, strings.TrimSpace(string(raw)), *ca, *state)
	}
	if args[0] != "run" {
		return errors.New("unknown agent command")
	}
	if (*binary == "") != (*model == "") {
		return errors.New("engine-binary and model-file must both be set")
	}
	if _, _, err := net.SplitHostPort(*listen); err != nil {
		return err
	}
	runner, err := agent.New(*state, *engine)
	if err != nil {
		return err
	}
	defer runner.Close()
	stateInfo, err := agent.Load(*state)
	if err != nil {
		return err
	}
	if stateInfo.Identity.Node.Connection == "outbound" {
		return runOutboundAgent(ctx, runner, *binary, *model, *contextSize)
	}
	return serveDirectAgent(ctx, runner, *listen, *binary, *model, *contextSize)
}

// newAgentServer builds the agent listener; timeouts bound slow clients, and there is no write timeout because
// inference responses stream for as long as the model generates.
func newAgentServer(listen string, handler http.Handler, tlsConfig *tls.Config) *http.Server {
	return &http.Server{
		Addr:              listen,
		Handler:           handler,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

// serveDirectAgent runs the HTTPS listener and optional managed engine until either ends, then withdraws and shuts down.
func serveDirectAgent(ctx context.Context, runner *agent.Runner, listen, binary, model string, contextSize int) error {
	tlsConfig, err := runner.TLSConfig()
	if err != nil {
		return err
	}
	server := newAgentServer(listen, runner.Handler(), tlsConfig)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	engineDone := make(chan struct{})
	engineErrors := make(chan error, 1)
	if binary != "" {
		go func() {
			defer close(engineDone)
			if err := runner.RunEngine(runCtx, binary, model, contextSize); err != nil {
				slog.Error("managed engine stopped", "reason", err)
				engineErrors <- err
				cancel()
			}
		}()
	} else {
		close(engineDone)
	}
	go runner.RunHeartbeats(runCtx, func(err error) { slog.Warn("heartbeat failed", "reason", err) })
	results := make(chan error, 1)
	go func() { results <- server.ListenAndServeTLS("", "") }()
	slog.Info("agent listening", "address", listen)
	select {
	case err = <-results:
		cancel()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-runCtx.Done():
		// Best effort withdrawal; heartbeat lease still bounds failure if the network is down.
		withdraw, done := context.WithTimeout(context.Background(), 3*time.Second)
		_ = runner.Heartbeat(withdraw, false)
		done()
		shutdown, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		err = server.Shutdown(shutdown)
		if err != nil {
			_ = server.Close()
		}
		cancel()
		select {
		case <-engineDone:
		case <-time.After(5 * time.Second):
			return errors.New("engine shutdown timeout")
		}
		select {
		case engineErr := <-engineErrors:
			return engineErr
		default:
		}
		return err
	}
}

func runOutboundAgent(ctx context.Context, r *agent.Runner, binary, model string, contextSize int) error {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		r.RunHeartbeats(work, func(err error) { slog.Warn("heartbeat failed", "reason", err) })
	}()
	engineDone := make(chan error, 1)
	if binary != "" {
		go func() { err := r.RunEngine(work, binary, model, contextSize); engineDone <- err; cancel() }()
	} else {
		engineDone <- nil
	}
	slog.Info("agent outbound connection started")
	r.RunOutbound(work, func(err error) { slog.Warn("outbound connection failed", "reason", err) })
	cancel()
	<-hbDone
	withdraw, done := context.WithTimeout(context.Background(), 3*time.Second)
	defer done()
	_ = r.Heartbeat(withdraw, false)
	return <-engineDone
}
