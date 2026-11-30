// Package webui serves the installer's browser interface on the loopback
// interface. Every API call needs a random per-run token that only the
// installer process and the browser window it opened know.
package webui

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"sync"
	"time"

	"localaiserver/installer/internal/progress"
)

//go:embed assets
var assets embed.FS

// StateSource provides the progress shown in the browser.
type StateSource interface {
	Snapshot() progress.Snapshot
}

// Server is the installer's local web interface.
type Server struct {
	listener net.Listener
	token    string
	state    StateSource
	http     *http.Server
	quit     chan struct{}
	quitOnce sync.Once
}

// Listen reserves a random loopback port. Nothing is served until Serve.
func Listen(state StateSource) (*Server, error) {
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{listener: listener, token: token, state: state, quit: make(chan struct{})}
	s.http = &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	return s, nil
}

// URL opens the interface. The token travels in the fragment, which browsers
// never send to servers, so it cannot end up in logs or Referer headers.
func (s *Server) URL() string {
	return "http://" + s.listener.Addr().String() + "/#token=" + s.token
}

// QuitRequested is closed when the user asks to close the installer.
func (s *Server) QuitRequested() <-chan struct{} {
	return s.quit
}

// Serve handles requests until ctx is cancelled, then shuts down gracefully.
func (s *Server) Serve(ctx context.Context) error {
	failed := make(chan error, 1)
	go func() { failed <- s.http.Serve(s.listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.http.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return nil
	}
}

func (s *Server) handler() http.Handler {
	static, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err) // the embedded directory is part of the binary
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.Handle("GET /api/state", s.requireToken(http.HandlerFunc(s.serveState)))
	mux.Handle("POST /api/quit", s.requireToken(http.HandlerFunc(s.serveQuit)))
	return s.checkHost(withSecurityHeaders(mux))
}

func (s *Server) serveState(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.state.Snapshot())
}

func (s *Server) serveQuit(w http.ResponseWriter, _ *http.Request) {
	s.quitOnce.Do(func() { close(s.quit) })
	w.WriteHeader(http.StatusNoContent)
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
