package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"localaiserver/internal/agent"
	"localaiserver/internal/catalog"
)

type agentSettings struct {
	ExistingModel string `json:"existing_model,omitempty"`
	// EmbeddingModel is the operator's embedding GGUF of the companion node (see startEmbedding).
	EmbeddingModel string `json:"embedding_model,omitempty"`
	Engine         string `json:"engine"`
	Binary         string `json:"binary"`
	Models         string `json:"models"`
}

type localAgent struct {
	tunnel   managedTunnel
	remoteMu sync.Mutex
	mu       sync.Mutex
	dir      string
	exe      string
	token    string
	cookie   string
	runner   *agent.Runner
	embed    companion // optional second node: the embedding model next to the chat model
	settings agentSettings
	ctx      context.Context
	stop     context.CancelFunc
	cancel   context.CancelFunc
	done     chan struct{}
}

// start requires a.mu to be held, or exclusive access during startup.
func (a *localAgent) start() error {
	state := filepath.Join(a.dir, "agent.json")
	if _, err := os.Stat(state); os.IsNotExist(err) {
		return nil
	}
	r, err := agent.New(state, a.settings.Engine)
	if err != nil {
		return err
	}
	s, err := agent.Load(state)
	if err != nil {
		return err
	}
	if s.Identity.Node.Connection != "outbound" {
		r.Close()
		return errors.New("outbound_identity_required")
	}
	node := s.Identity.Node
	_, embedErr := os.Stat(a.embeddingState())
	reserved := uint64(0)
	if embedErr == nil {
		reserved = embeddingRAMReserve
	}
	r.Manager = agent.NewModelManager(a.settings.Models, a.settings.Binary, a.settings.Engine, node.UpstreamModel, node.Capacity,
		agent.WithRuntimeDir(filepath.Join(a.dir, "runtimes")), agent.WithReservedRAM(reserved))
	r.Manager.ExistingModel = a.settings.ExistingModel
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancel = cancel
	a.runner = r
	a.done = make(chan struct{})
	go runOutbound(ctx, cancel, r, a.done)
	if embedErr == nil {
		return a.startEmbedding()
	}
	return nil
}

func runOutbound(ctx context.Context, cancel context.CancelFunc, r *agent.Runner, done chan struct{}) {
	defer close(done)
	heartbeatDone := make(chan struct{})
	go func() { defer close(heartbeatDone); r.RunHeartbeats(ctx, func(error) {}) }()
	r.RunOutbound(ctx, func(error) {})
	cancel()
	<-heartbeatDone
	r.Close()
}

// stopRunner waits for the outbound loop to finish; callers hold a.mu or have exclusive access.
func (a *localAgent) stopRunner() {
	a.embed.stop()
	if a.cancel == nil {
		return
	}
	a.cancel()
	<-a.done
	a.runner = nil
	a.cancel = nil
}

type agentUIOptions struct {
	dir     string
	catalog string
	port    int
	launch  bool
	quiet   bool
}

func parseAgentUIFlags(args []string) (agentUIOptions, error) {
	flags := flag.NewFlagSet("agent-ui", flag.ContinueOnError)
	userDir, err := os.UserConfigDir()
	if err != nil {
		return agentUIOptions{}, err
	}
	var o agentUIOptions
	flags.StringVar(&o.dir, "dir", filepath.Join(userDir, "KI-Basis", "agent"), "private agent data directory")
	flags.IntVar(&o.port, "port", 3100, "loopback setup port")
	flags.BoolVar(&o.launch, "open-browser", true, "open local setup browser")
	flags.StringVar(&o.catalog, "catalog", "", "optional local model catalog; must match the gateway's (default: catalog.local.json in --dir)")
	flags.BoolVar(&o.quiet, "quiet-setup", false, "keep setup session links out of service logs")
	return o, flags.Parse(args)
}

func prepareAgentDir(o agentUIOptions) (string, error) {
	absolute, err := filepath.Abs(o.dir)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return "", err
	}
	if o.catalog == "" {
		o.catalog = filepath.Join(absolute, "catalog.local.json")
	}
	return absolute, catalog.LoadLocal(o.catalog)
}

func (o agentUIOptions) announceExisting(link string) {
	if !o.quiet {
		fmt.Fprintln(os.Stdout, "Agent-Einrichtung (bereits geöffnet):", link)
	}
	if o.launch {
		openBrowser(link)
	}
}

// acquireAgentLock reports reused when another process already serves this directory.
func acquireAgentLock(dir string, o agentUIOptions) (release func(), reused bool, err error) {
	if link, ok := reuseSetupSession(dir); ok {
		o.announceExisting(link)
		return nil, true, nil
	}
	release, lockErr := lockProcessFile(dir, ".agent.lock")
	if lockErr == nil {
		return release, false, nil
	}
	// Another launch may still be preparing its session file.
	for i := 0; i < 20; i++ {
		if link, ok := reuseSetupSession(dir); ok {
			o.announceExisting(link)
			return nil, true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, false, lockErr
}

func findEngineBinary(exe string) string {
	base := filepath.Dir(exe)
	for _, candidate := range []string{
		filepath.Join(base, "llama-server"),
		filepath.Join(base, "llama-server.exe"),
		filepath.Join(base, "runtime", "llama-server"),
		filepath.Join(base, "runtime", "llama-server.exe"),
		"/workspace/llama-runtime/llama-server",
		"/workspace/llama.cpp/build/bin/llama-server",
	} {
		if _, e := os.Stat(candidate); e == nil {
			return candidate
		}
	}
	path, _ := exec.LookPath("llama-server")
	return path
}

func newLocalAgent(ctx context.Context, stop context.CancelFunc, dir string) (*localAgent, error) {
	a := &localAgent{dir: dir, ctx: ctx, stop: stop}
	a.settings = agentSettings{Engine: "http://127.0.0.1:8082", Models: filepath.Join(dir, "models")}
	a.exe, _ = os.Executable()
	a.settings.Binary = findEngineBinary(a.exe)
	settingsPath := filepath.Join(dir, "settings.json")
	if data, e := os.ReadFile(settingsPath); e == nil {
		if err := json.Unmarshal(data, &a.settings); err != nil {
			return nil, err
		}
	}
	if _, e := os.Stat(settingsPath); os.IsNotExist(e) {
		if engine := pickEnginePort(); engine != "" {
			a.settings.Engine = engine
		}
	}
	return a, nil
}

func listenSetup(port int) (net.Listener, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)))
	if err != nil && port == 3100 {
		// Keep explicit custom ports strict; the default may choose another free setup port.
		listener, err = net.Listen("tcp", "127.0.0.1:0")
	}
	return listener, err
}

func agentUICommand(args []string) error { return runAgentUI(context.Background(), args) }

// runAgentUI serves the agent until parent ends or the process is signalled; a Windows service stops it through parent.
func runAgentUI(parent context.Context, args []string) error {
	opts, err := parseAgentUIFlags(args)
	if err != nil {
		return err
	}
	dir, err := prepareAgentDir(opts)
	if err != nil {
		return err
	}
	release, reused, err := acquireAgentLock(dir, opts)
	if err != nil || reused {
		return err
	}
	defer release()
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := newLocalAgent(ctx, stop, dir)
	if err != nil {
		return err
	}
	if err = a.start(); err != nil {
		return err
	}
	defer a.stopRunner()
	listener, err := listenSetup(opts.port)
	if err != nil {
		return err
	}
	defer listener.Close()
	return a.serveSetup(listener, opts)
}

func (a *localAgent) serveSetup(listener net.Listener, o agentUIOptions) error {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	a.token = hex.EncodeToString(random[:])
	a.cookie = "ki_setup_" + fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	api, protected := buildAPI(a.routes())
	server := &http.Server{
		Handler:           a.handler(api, protected, listener.Addr().String()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       180 * time.Second,
		WriteTimeout:      180 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	exit := make(chan error, 1)
	go func() { exit <- server.Serve(listener) }()
	address := "http://" + listener.Addr().String()
	sessionPath := filepath.Join(a.dir, ".ui-session.json")
	sessionData, _ := json.Marshal(setupSession{address, a.token})
	if e := writePrivate(sessionPath, sessionData); e != nil {
		return e
	}
	defer os.Remove(sessionPath)
	a.resumeTunnel()
	setupURL := address + "/#" + a.token
	if !o.quiet {
		fmt.Fprintln(os.Stdout, "Agent-Einrichtung (nur lokal):", setupURL)
	}
	if o.launch {
		openBrowser(setupURL)
	}
	return awaitShutdown(a.ctx, server, exit)
}

func awaitShutdown(ctx context.Context, server *http.Server, exit <-chan error) error {
	var err error
	select {
	case err = <-exit:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
