package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// loginLinkTTL bounds how long a one-time login link stays valid.
const loginLinkTTL = 10 * time.Minute

const loginPathPrefix = "/login/"

// loginRelay hands the browser to target exactly once, so the credential never appears in a process
// argument list or in the history of the launcher page.
type loginRelay struct {
	target  string
	token   string
	expires time.Time
	now     func() time.Time
	mu      sync.Mutex
	used    bool
}

func newLoginRelay(target string, now func() time.Time) (*loginRelay, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	return &loginRelay{target: target, token: hex.EncodeToString(random[:]), expires: now().Add(loginLinkTTL), now: now}, nil
}

// claim reports whether token is the unused, unexpired link and consumes it.
func (r *loginRelay) claim(token string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.used || r.now().After(r.expires) || subtle.ConstantTimeCompare([]byte(token), []byte(r.token)) != 1 {
		return false
	}
	r.used = true
	return true
}

// handler answers only loopback peers with a matching Host header (DNS rebinding) on the secret path.
func (r *loginRelay) handler(host string, done func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		peer, _, err := net.SplitHostPort(req.RemoteAddr)
		if ip := net.ParseIP(peer); err != nil || ip == nil || !ip.IsLoopback() || req.Host != host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		token, ok := strings.CutPrefix(req.URL.Path, loginPathPrefix)
		if !ok || !r.claim(token) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Redirect(w, req, r.target, http.StatusFound)
		done()
	})
}

// serveLoginRelay opens a one-time link in the browser and returns after it was used or expired.
func serveLoginRelay(target string, open func(string)) error {
	if !loopbackTarget(target) {
		return errors.New("login_target_invalid")
	}
	relay, err := newLoginRelay(target, time.Now)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	finished := make(chan struct{})
	var once sync.Once
	server := &http.Server{
		Handler:           relay.handler(listener.Addr().String(), func() { once.Do(func() { close(finished) }) }),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	open("http://" + listener.Addr().String() + loginPathPrefix + relay.token)
	select {
	case <-finished:
		time.Sleep(200 * time.Millisecond) // lets the redirect reach the browser before the listener closes
	case <-time.After(loginLinkTTL):
	}
	return nil
}

// loopbackTarget accepts only plain-HTTP loopback addresses so the relay cannot be turned into an open redirect.
func loopbackTarget(target string) bool {
	u, err := url.Parse(target)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.User == nil
}

// loginGrant is what the elevated helper returns to the unprivileged launcher.
type loginGrant struct {
	Target string `json:"target"`
}

// printGrant runs as administrator: it resolves the login target of role and prints it as JSON.
func printGrant(out io.Writer, role, dir string) error {
	if os.Geteuid() != 0 {
		return errors.New("administrator rights required")
	}
	if role == roleAgent {
		startRoleService(role)
	}
	target, err := waitForTarget(role, dir)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(loginGrant{Target: target})
}

// waitForTarget polls briefly because a service started a moment ago may not have written its credentials yet.
func waitForTarget(role, dir string) (string, error) {
	for i := 0; i < 60; i++ {
		if target := localTarget(role, dir); hasFragment(target) {
			return target, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", fmt.Errorf("%s_not_ready", role)
}

func hasFragment(target string) bool {
	u, err := url.Parse(target)
	return err == nil && u.Fragment != ""
}

// elevatedTarget asks the OS for administrator consent and reads the login target from the helper.
func elevatedTarget(role, dir string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	args := []string{"open", "--grant-json", "--dir", dir}
	if role == roleAgent {
		args = append(args, "--agent")
	}
	raw, err := runElevated(exe, args)
	if err != nil {
		return "", err
	}
	var grant loginGrant
	if json.Unmarshal(raw, &grant) != nil || !loopbackTarget(grant.Target) {
		return "", errors.New("login_grant_invalid")
	}
	return grant.Target, nil
}
