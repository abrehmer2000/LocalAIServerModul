// Package webui serves the installer's browser interface on the loopback
// interface. Every API call needs a random per-run token that only the
// installer process and the browser window it opened know.
//
// The page is generic: it shows a View and sends back the chosen Action,
// see view.go.
package webui

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

//go:embed assets
var assets embed.FS

// Server is the installer's local web interface.
type Server struct {
	listener net.Listener
	token    string
	session  Session
	http     *http.Server
	contact  atomic.Int64 // unix nanoseconds of the last authenticated request
}

// Listen reserves a random loopback port. Nothing is served until Serve.
func Listen(session Session) (*Server, error) {
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{listener: listener, token: token, session: session}
	s.contact.Store(time.Now().UnixNano())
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

// LastContact is when the page last talked to the installer; the page asks
// every second while it is open.
func (s *Server) LastContact() time.Time {
	return time.Unix(0, s.contact.Load())
}

// URL opens the interface. The token travels in the fragment, which browsers
// never send to servers, so it cannot end up in logs or Referer headers.
func (s *Server) URL() string {
	return "http://" + s.listener.Addr().String() + "/#token=" + s.token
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
	mux.Handle("GET /api/view", s.requireToken(http.HandlerFunc(s.serveView)))
	mux.Handle("POST /api/action", s.requireToken(http.HandlerFunc(s.serveAction)))
	return s.checkHost(withSecurityHeaders(mux))
}

func (s *Server) serveView(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.session.View())
}

// actionRequest is the body of POST /api/action.
type actionRequest struct {
	Action string `json:"action"`
	Input
}

func (s *Server) serveAction(w http.ResponseWriter, r *http.Request) {
	var req actionRequest
	decoder := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req.Action == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch err := s.session.Act(req.Action, req.Input); {
	case errors.Is(err, ErrUnavailable):
		http.Error(w, "action not available", http.StatusConflict)
	case err != nil:
		http.Error(w, "action failed", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
