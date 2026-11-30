package launcher

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The control interface listens on a random loopback port. Its address and
// a per-run token are in a file only the user can read.
type controlInfo struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func controlPath(dataDir string) string { return filepath.Join(dataDir, "launcher-control.json") }

type controlServer struct {
	server *http.Server
	path   string
}

func startControl(dataDir string, status func() []ServiceStatus, stop context.CancelFunc) (*controlServer, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(b[:])
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	host := listener.Addr().String()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Status{Services: status()})
	})
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		stop()
	})
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		supplied, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Host != host || subtle.ConstantTimeCompare([]byte(supplied), []byte(token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
	c := &controlServer{
		server: &http.Server{Handler: guarded, ReadHeaderTimeout: 5 * time.Second},
		path:   controlPath(dataDir),
	}
	info, _ := json.Marshal(controlInfo{URL: "http://" + host, Token: token})
	if err := os.WriteFile(c.path, info, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	go func() { _ = c.server.Serve(listener) }()
	return c, nil
}

func (c *controlServer) close() {
	os.Remove(c.path)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.server.Shutdown(ctx)
}

// Status is the state of a running supervisor.
type Status struct {
	Services []ServiceStatus `json:"services"`
}

// ErrNotRunning means no supervisor is running for this user.
var ErrNotRunning = errors.New("KI-Basis is not running")

// GetStatus asks the running supervisor for its state.
func GetStatus(ctx context.Context, dataDir string) (Status, error) {
	var s Status
	resp, err := controlRequest(ctx, dataDir, http.MethodGet, "/status")
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	return s, json.NewDecoder(resp.Body).Decode(&s)
}

// Stop asks the running supervisor to stop its services and waits until it
// has ended. Nothing running is not an error.
func Stop(ctx context.Context, dataDir string) error {
	resp, err := controlRequest(ctx, dataDir, http.MethodPost, "/stop")
	if errors.Is(err, ErrNotRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	resp.Body.Close()
	for {
		// The lock is released only when the supervisor process has ended.
		if release, err := lock(filepath.Join(dataDir, "launcher.lock")); err == nil {
			release()
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("KI-Basis did not stop in time: %w", ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// supervisorRunning reports whether a supervisor holds the lock.
func supervisorRunning(dataDir string) bool {
	release, err := lock(filepath.Join(dataDir, "launcher.lock"))
	if err != nil {
		return errors.Is(err, ErrAlreadyRunning)
	}
	release()
	return false
}

func controlRequest(ctx context.Context, dataDir, method, path string) (*http.Response, error) {
	raw, err := os.ReadFile(controlPath(dataDir))
	if os.IsNotExist(err) {
		return nil, ErrNotRunning
	}
	if err != nil {
		return nil, err
	}
	var info controlInfo
	if err := json.Unmarshal(raw, &info); err != nil || !strings.HasPrefix(info.URL, "http://127.0.0.1:") {
		return nil, errors.New("launcher-control.json is invalid")
	}
	req, err := http.NewRequestWithContext(ctx, method, info.URL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		// The lock tells a file left by a supervisor that was killed (lock
		// free: nothing runs) from a supervisor that hangs (lock held).
		if supervisorRunning(dataDir) {
			return nil, fmt.Errorf("KI-Basis läuft, antwortet aber nicht: %w", err)
		}
		return nil, ErrNotRunning
	}
	if resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("launcher control %s: %s", path, resp.Status)
	}
	return resp, nil
}
