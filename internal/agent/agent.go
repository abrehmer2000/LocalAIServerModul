// Package agent enrolls a device and exposes a local engine only to the authenticated gateway.
package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/config"
	"localaiserver/internal/management"
	"localaiserver/internal/pki"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// State is the persisted enrollment: gateway origin, node identity and private key.
type State struct {
	Gateway    string              `json:"gateway"`
	Identity   management.Identity `json:"identity"`
	PrivateKey string              `json:"private_key"`
}

func client(ca []byte, pair *tls.Certificate) (*http.Client, error) {
	roots, err := pki.Roots(ca)
	if err != nil {
		return nil, err
	}
	// Device certificates come from the same CA, so the CA alone would let a node registered under the
	// Zentrale's host name pose as the Zentrale; only the gateway identity is accepted.
	tc := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, VerifyConnection: func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 || cs.PeerCertificates[0].Subject.CommonName != pki.GatewayIdentity {
			return errors.New("gateway identity required")
		}
		return nil
	}}
	if pair != nil {
		tc.Certificates = []tls.Certificate{*pair}
	}
	transport := &http.Transport{TLSClientConfig: tc, Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: noRedirect}, nil
}

func post(ctx context.Context, c *http.Client, endpoint string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return errors.New("gateway control connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("gateway rejected control request (HTTP %d)", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(out)
}

func gatewayURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return errors.New("gateway must be HTTPS origin without path or credentials")
	}
	return nil
}

// Join enrolls this device at the gateway with a one-time token and writes the state file to path.
func Join(ctx context.Context, gateway, token, caFile, path string) error {
	return JoinWithCertificate(ctx, gateway, token, caFile, path, nil)
}

// JoinWithCertificate is Join over mTLS with pair; slot joins present the parent device's certificate with it.
func JoinWithCertificate(ctx context.Context, gateway, token, caFile, path string, pair *tls.Certificate) error {
	if err := gatewayURL(gateway); err != nil {
		return err
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		return errors.New("state already exists or cannot be inspected")
	}
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return err
	}
	c, err := client(ca, pair)
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	key, csr, err := pki.CSR()
	if err != nil {
		return err
	}
	var identity management.Identity
	if err = post(ctx, c, gateway+"/internal/join", management.JoinRequest{Token: token, CSR: string(csr)}, &identity); err != nil {
		return err
	}
	state := State{Gateway: gateway, Identity: identity, PrivateKey: string(key)}
	if _, err = validate(state); err != nil {
		return err
	}
	// Reserve the final path exclusively so concurrent joins never overwrite an identity.
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(state, "", "  ")
	return writeFileAtomic(path, data, false)
}

// Load reads and decodes the state file at path.
func Load(path string) (State, error) {
	var s State
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 64<<10))
	d.DisallowUnknownFields()
	if err = d.Decode(&s); err != nil {
		return s, err
	}
	_, err = validate(s)
	return s, err
}

func validate(s State) (tls.Certificate, error) {
	if err := gatewayURL(s.Gateway); err != nil {
		return tls.Certificate{}, err
	}
	if err := config.ValidateNode(s.Identity.Node); err != nil {
		return tls.Certificate{}, err
	}
	pair, err := tls.X509KeyPair([]byte(s.Identity.Certificate), []byte(s.PrivateKey))
	if err != nil {
		return pair, errors.New("invalid device credentials")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return pair, err
	}
	roots, err := pki.Roots([]byte(s.Identity.CA))
	if err != nil {
		return pair, err
	}
	u, _ := url.Parse(s.Identity.Node.URL)
	if cert.Subject.CommonName != "node:"+s.Identity.Node.ID {
		return pair, errors.New("invalid device certificate identity")
	}
	_, err = cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: u.Hostname(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	return pair, err
}

// Runner serves the authenticated gateway endpoint and forwards requests to the local engine instances.
type Runner struct {
	Manager   *ModelManager
	keys      keyring // API key of the engine started by RunEngine
	scanners  scannerSet
	mu        sync.RWMutex
	state     State
	pair      tls.Certificate
	path      string
	upstream  *url.URL
	transport *http.Transport
	insts     sync.Map          // host -> *instState
	instances func() []*url.URL // test seam; nil uses the manager
	slotsFn   func() []int      // test seam for per-instance slots
	// SlotSync receives the slot grants and revoked slot devices of a heartbeat answer; set on the machine's main node only.
	// It must return at once: joining and stopping slots takes far longer than a heartbeat lease.
	SlotSync func(grants []management.SlotGrant, revoked []string)
	// SlotAcks lists the unconfirmed outcomes of slot grants to send; SlotAcked is told which were received.
	SlotAcks  func() ([]management.SlotAck, []string)
	SlotAcked func([]management.SlotAck, []string)
}

// enrollment returns the gateway, CA and client certificate of this node; slots of the same machine enroll at the same
// gateway and prove with the certificate that the machine owns the grant.
func (r *Runner) enrollment() (gateway, ca string, pair tls.Certificate) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.state.Gateway, r.state.Identity.CA, r.pair
}

// New loads the enrollment state from path and builds a Runner for the loopback engine at engineURL.
func New(path, engineURL string) (*Runner, error) {
	s, err := Load(path)
	if err != nil {
		return nil, err
	}
	pair, err := validate(s)
	if err != nil {
		return nil, err
	}
	if err := ValidateEngineURL(engineURL); err != nil {
		return nil, err
	}
	u, _ := url.Parse(engineURL)
	// ResponseHeaderTimeout is 15 minutes (no overall request timeout exists): llama-server sends
	// headers only after prompt processing, which can take minutes on CPU for long prompts.
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		ResponseHeaderTimeout: 15 * time.Minute,
		MaxConnsPerHost:       s.Identity.Node.Capacity + 2,
		IdleConnTimeout:       30 * time.Second,
	}
	return &Runner{state: s, pair: pair, path: path, upstream: u, transport: transport}, nil
}

// Close stops the model manager, if any, and releases idle upstream connections.
func (r *Runner) Close() {
	if r.Manager != nil {
		r.Manager.Close()
	}
	r.transport.CloseIdleConnections()
}

// TLSConfig returns the server config that requires a client certificate issued by the enrolled CA.
func (r *Runner) TLSConfig() (*tls.Config, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	roots, err := pki.Roots([]byte(r.state.Identity.CA))
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			r.mu.RLock()
			defer r.mu.RUnlock()
			pair := r.pair
			return &pair, nil
		},
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || cs.PeerCertificates[0].Subject.CommonName != pki.GatewayIdentity {
				return errors.New("gateway identity required")
			}
			return nil
		},
	}, nil
}

// Heartbeat sends one status report, including the model manager report, to the gateway.
func (r *Runner) Heartbeat(ctx context.Context, ready bool) error {
	r.mu.RLock()
	state, pair := r.state, r.pair
	r.mu.RUnlock()
	c, err := client([]byte(state.Identity.CA), &pair)
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	var response management.HeartbeatResponse
	heartbeat := management.Heartbeat{Ready: ready}
	if r.Manager != nil {
		report := r.Manager.Report()
		heartbeat.Report = &report
		if report.State == management.StateStopped || report.State == management.StateError {
			heartbeat.Ready = false
		}
	}
	if r.SlotAcks != nil {
		heartbeat.SlotAcks, heartbeat.DroppedSlots = r.SlotAcks()
	}
	if err = post(ctx, c, state.Gateway+"/internal/heartbeat", heartbeat, &response); err != nil {
		return err
	}
	if r.SlotAcked != nil {
		r.SlotAcked(heartbeat.SlotAcks, heartbeat.DroppedSlots)
	}
	if r.Manager != nil {
		r.Manager.SetCapacityLimit(response.Capacity)
		r.Manager.Apply(ctx, response.Plan)
	}
	if r.SlotSync != nil && len(response.SlotGrants)+len(response.RevokedSlots) > 0 {
		r.SlotSync(response.SlotGrants, response.RevokedSlots)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return err
	}
	if time.Until(cert.NotAfter) > 30*24*time.Hour {
		return nil
	}
	return r.renew(ctx, c, state)
}

// renew requests a fresh certificate, stores it on disk before switching to it and then swaps the in-memory identity.
func (r *Runner) renew(ctx context.Context, c *http.Client, state State) error {
	key, csr, err := pki.CSR()
	if err != nil {
		return err
	}
	var identity management.Identity
	if err = post(ctx, c, state.Gateway+"/internal/renew", map[string]string{"csr": string(csr)}, &identity); err != nil {
		return err
	}
	renewed := State{Gateway: state.Gateway, Identity: identity, PrivateKey: string(key)}
	newPair, err := validate(renewed)
	if err != nil {
		return err
	}
	if err = writeStateAtomic(r.path, renewed); err != nil {
		return err
	}
	r.mu.Lock()
	r.state = renewed
	r.pair = newPair
	r.mu.Unlock()
	return nil
}

// writeStateAtomic replaces the identity file through a synced temp file so a crash never leaves a partial file.
func writeStateAtomic(path string, st State) error {
	data, _ := json.MarshalIndent(st, "", "  ")
	return writeFileAtomic(path, data, true)
}

// writeFileAtomic writes data to a synced temp file next to path and moves it into place, so a crash never leaves
// a partial file. Without overwrite an existing file is kept and an error is returned (the move is a hard link).
func writeFileAtomic(path string, data []byte, overwrite bool) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if overwrite {
		return os.Rename(temp.Name(), path)
	}
	err = os.Link(temp.Name(), path)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	// Some file systems (FAT, exFAT) have no hard links: exclusive create still never overwrites, only atomicity is lost.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// RunHeartbeats sends a heartbeat every 5 seconds until ctx ends; failures go to onError.
func (r *Runner) RunHeartbeats(ctx context.Context, onError func(error)) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		if err := r.Heartbeat(ctx, r.Ready(ctx)); err != nil && ctx.Err() == nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

// ValidateEngineURL accepts only a plain HTTP loopback origin with an explicit port.
func ValidateEngineURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || !config.IsLoopback(u.Hostname()) || u.Port() == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("engine must be an HTTP loopback IP origin with port")
	}
	return nil
}
