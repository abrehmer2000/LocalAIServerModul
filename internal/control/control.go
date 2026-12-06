// Package control implements one-time enrollment and certificate-authenticated heartbeats.
package control

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/management"
	"localaiserver/internal/pki"
	"localaiserver/internal/pool"
	"localaiserver/internal/store"
	"localaiserver/internal/tunnel"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Lease is how long a heartbeat keeps a node ready.
const Lease = 20 * time.Second

const (
	maxBodyBytes = 16 << 10
	// Stored in place of codes a newer agent sends that this gateway does not know.
	stateUnknown = "unknown"
	errorUnknown = "unknown_error"
)

// Service is the control plane: enrollment, heartbeats, tunnel tasks and the admin API.
type Service struct {
	config          config.Config
	gatewayCert     atomic.Pointer[x509.Certificate] // swapped when the gateway certificate is reissued
	gatewayPair     atomic.Pointer[tls.Certificate]  // client certificate for dialing agents, swapped with it
	reports         map[string]management.Report
	broker          *tunnel.Broker
	store           *store.Store
	pool            *pool.Pool
	authority       *pki.Authority
	clientTLS       *tls.Config
	mu              sync.Mutex
	hubMu           sync.Mutex // serializes library approval and removal (check, store, catalog)
	autoStarting    sync.Map   // node id -> struct{}: an automatic slot start is running
	overviewAt      sync.Map   // key id -> time of the last audited overview read
	states          map[string]bool
	seen            map[string]time.Time
	warned          map[string]bool
	rev             revocations
	keyAdmin        keyAdmin
	revokedAt       time.Time
	revokedByParent map[string][]string
	// droppedSlots: revoked slot devices whose agent has confirmed them as stopped.
	droppedSlots map[string]bool
	resolve      func(context.Context, *http.Client, string) (management.Model, error) // network catalog lookup
	hubBase      string                                                                // Hugging Face origin of library lookups
}

// Fingerprint returns the hex SHA-256 of der.
func Fingerprint(der []byte) string { h := sha256.Sum256(der); return hex.EncodeToString(h[:]) }

// TokenHash returns the hex SHA-256 of an enrollment token.
func TokenHash(token string) string { return Fingerprint([]byte(token)) }

// New builds the control service from the CA and gateway certificate and restores enrolled devices.
func New(c config.Config, store *store.Store, p *pool.Pool) (*Service, error) {
	a, err := pki.Load(c.ControlCACert, c.ControlCAKey)
	if err != nil {
		return nil, err
	}
	pair, err := tls.LoadX509KeyPair(c.TLSCert, c.TLSKey)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	// After a CA migration, agent certificates issued by the retired CA stay valid until they renew.
	roots, err := pki.Roots(append(append([]byte{}, a.PEM...), pki.LegacyPEM(c.ControlCACert)...))
	if err != nil {
		return nil, err
	}
	if cert.Subject.CommonName != pki.GatewayIdentity {
		return nil, errors.New("gateway TLS certificate must use installation gateway identity")
	}
	if _, err = cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil, err
	}
	if a.IsEd25519() {
		slog.Warn("Installations-CA nutzt Ed25519: Windows-, macOS- und Browser-Clients können die Zentrale nicht erreichen; " +
			"siehe UPGRADE.md (CA-Umstellung)")
	}
	s := &Service{
		config:    c,
		reports:   map[string]management.Report{},
		broker:    tunnel.New(),
		store:     store,
		pool:      p,
		authority: a,
		states:    map[string]bool{},
		seen:      map[string]time.Time{},
		warned:    map[string]bool{},
		resolve:   catalog.Resolve,
		hubBase:   catalog.HubBase,
		clientTLS: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ClientCAs: roots},
	}
	s.clientTLS.GetClientCertificate = s.clientCertificate
	s.gatewayCert.Store(cert)
	s.gatewayPair.Store(&pair)
	if err = s.loadHub(context.Background()); err != nil {
		return nil, err
	}
	devices, err := store.Devices(context.Background())
	if err != nil {
		return nil, err
	}
	for _, d := range devices {
		if !d.Revoked {
			if err = s.add(d.Node); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// SetGatewayCertificate makes pair the certificate presented to agents and leaf the one enrollment host checks run against.
func (s *Service) SetGatewayCertificate(pair *tls.Certificate, leaf *x509.Certificate) {
	s.gatewayPair.Store(pair)
	s.gatewayCert.Store(leaf)
}

// clientCertificate reads the live pair so a renewed certificate is used by already configured node transports.
func (s *Service) clientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	return s.gatewayPair.Load(), nil
}

// TLSConfig permits API clients without certificates but verifies any presented device certificate.
func (s *Service) TLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.VerifyClientCertIfGiven, ClientCAs: s.clientTLS.ClientCAs}
}

func (s *Service) add(n config.Node) error {
	tlsConfig := s.clientTLS.Clone()
	tlsConfig.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 || cs.PeerCertificates[0].Subject.CommonName != "node:"+n.ID {
			return errors.New("unexpected device identity")
		}
		return nil
	}
	err := s.pool.AddDynamic(n, tlsConfig, func() pool.Auth { return s.rev.authorized(s.store, n.ID) })
	if err == nil && n.Connection == "outbound" {
		s.pool.SetTransport(n.ID, s.broker.Transport(n.ID))
	}
	return err
}

// Handler serves the certificate-authenticated /internal endpoints.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/join", s.join)
	mux.HandleFunc("POST /internal/join/check", s.joinCheck)
	mux.HandleFunc("POST /internal/heartbeat", s.heartbeat)
	mux.HandleFunc("POST /internal/renew", s.renew)
	mux.HandleFunc("POST /internal/agent-events", s.agentEvent)
	mux.HandleFunc("GET /internal/tasks", s.pollTask)
	mux.HandleFunc("GET /internal/tasks/{id}/cancel", s.watchTask)
	mux.HandleFunc("POST /internal/tasks/{id}/result", s.taskResult)
	return mux
}

func decode(w http.ResponseWriter, r *http.Request, v any) error { return decodeBody(w, r, v, true) }

// decodeAgent ignores unknown fields so newer agents keep working against this gateway.
func decodeAgent(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeBody(w, r, v, false)
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any, strict bool) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if strict {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func deny(w http.ResponseWriter, status int) {
	respond(w, status, map[string]string{"error": "control request rejected"})
}

func (s *Service) issue(csr string, n config.Node) (string, string, error) {
	u, err := url.Parse(n.URL)
	if err != nil {
		return "", "", err
	}
	cert, err := s.authority.Sign([]byte(csr), "node:"+n.ID, u.Hostname(), false)
	if err != nil {
		return "", "", err
	}
	b, _ := pem.Decode(cert)
	return string(cert), Fingerprint(b.Bytes), nil
}

func (s *Service) join(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var req management.JoinRequest
	if err := decode(w, r, &req); err != nil || len(req.Token) != 67 {
		deny(w, 400)
		return
	}
	caller, _, _ := s.authenticate(r) // a slot token only works for the machine it was issued to
	n, cert, err := s.store.Join(r.Context(), TokenHash(req.Token), func(n config.Node) (string, string, error) {
		if n.DeviceID != "" && n.DeviceID != caller.ID {
			return "", "", store.ErrCredential
		}
		if err := s.pool.CheckDescriptor(n); err != nil {
			return "", "", err
		}
		return s.issue(req.CSR, n)
	})
	if err != nil {
		if !errors.Is(err, store.ErrCredential) {
			deny(w, 503)
		} else {
			deny(w, 401)
		}
		return
	}
	if err = s.add(n); err != nil {
		deny(w, 503)
		return
	}
	respond(w, 201, management.Identity{Node: n, Certificate: cert, CA: string(s.authority.PEM)})
}

func (s *Service) authenticate(r *http.Request) (config.Node, string, error) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return config.Node{}, "", store.ErrCredential
	}
	cert := r.TLS.PeerCertificates[0]
	id := cert.Subject.CommonName
	if len(id) < 6 || id[:5] != "node:" {
		return config.Node{}, "", store.ErrCredential
	}
	fingerprint := Fingerprint(cert.Raw)
	n, err := s.store.Device(r.Context(), id[5:], fingerprint)
	return n, fingerprint, err
}

func (s *Service) renew(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, old, err := s.authenticate(r)
	if err != nil {
		deny(w, 401)
		return
	}
	var req struct {
		CSR string `json:"csr"`
	}
	if err = decode(w, r, &req); err != nil {
		deny(w, 400)
		return
	}
	cert, fingerprint, err := s.issue(req.CSR, n)
	if err != nil {
		deny(w, 400)
		return
	}
	if err = s.store.Renew(r.Context(), n.ID, old, fingerprint); err != nil {
		deny(w, 503)
		return
	}
	respond(w, 200, management.Identity{Node: n, Certificate: cert, CA: string(s.authority.PEM)})
}

// Monitor records lease loss; routing independently enforces the deadline on every selection.
func (s *Service) Monitor(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s.mu.Lock()
			_ = s.store.ExpireSlotGrants(ctx) // an unused token must not outlive its time-to-live in the database
			for id, last := range s.seen {
				if now.Sub(last) > Lease && s.states[id] {
					auditCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
					err := s.store.Append(auditCtx, store.Event{Type: "node.lease_expired", NodeID: id, Actor: "gateway", Outcome: "unavailable"})
					cancel()
					if err == nil {
						s.states[id] = false
						s.broker.CancelNode(id) // fail pending/undelivered tunnel jobs now, not at timeout
					}
				}
			}
			s.mu.Unlock()
		}
	}
}

// Close stops the tunnel broker.
func (s *Service) Close() { s.broker.Close() }
func (s *Service) pollTask(w http.ResponseWriter, r *http.Request) {
	n, _, err := s.authenticate(r)
	if err != nil || n.Connection != "outbound" {
		deny(w, 401)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), tunnel.PollTimeout)
	defer cancel()
	task, err := s.broker.Poll(ctx, n.ID)
	if err != nil {
		w.WriteHeader(204)
		return
	}
	respond(w, 200, task)
}

func (s *Service) watchTask(w http.ResponseWriter, r *http.Request) {
	n, _, err := s.authenticate(r)
	if err != nil {
		deny(w, 401)
		return
	}
	ctx, ok := s.broker.Context(n.ID, r.PathValue("id"))
	if !ok {
		w.WriteHeader(410)
		return
	}
	select {
	case <-ctx.Done():
		w.WriteHeader(410)
	case <-r.Context().Done():
	case <-time.After(tunnel.PollTimeout):
		w.WriteHeader(204)
	}
}

func (s *Service) taskResult(w http.ResponseWriter, r *http.Request) {
	n, _, err := s.authenticate(r)
	if err != nil {
		deny(w, 401)
		return
	}
	jobContext, ok := s.broker.Context(n.ID, r.PathValue("id"))
	if !ok {
		w.WriteHeader(410)
		return
	}
	// Bound slow uploads by the inference deadline and interrupt reads on client cancellation.
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(time.Hour)
	if d, ok := jobContext.Deadline(); ok {
		deadline = d
	}
	_ = rc.SetReadDeadline(deadline)
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-jobContext.Done():
			_ = rc.SetReadDeadline(time.Now())
		case <-finished:
		}
	}()
	status, err := strconv.Atoi(r.Header.Get("X-Inference-Status"))
	if err != nil || status < 200 || status > 599 {
		deny(w, 400)
		return
	}
	if err = s.broker.Deliver(r.Context(), n.ID, r.PathValue("id"), status, r.Header.Get("Content-Type"), r.Body); err != nil {
		w.WriteHeader(410)
		return
	}
	w.WriteHeader(204)
}

func (s *Service) agentEvent(w http.ResponseWriter, r *http.Request) {
	n, _, err := s.authenticate(r)
	if err != nil {
		deny(w, 401)
		return
	}
	var in struct {
		Action string `json:"action"`
	}
	allowed := map[string]bool{
		"backup_export_requested":     true,
		"settings_change_requested":   true,
		"settings_changed":            true,
		"autostart_enable_requested":  true,
		"autostart_disable_requested": true,
		"autostart_enabled":           true,
		"autostart_disabled":          true,
	}
	if decodeAgent(w, r, &in) != nil || !allowed[in.Action] {
		deny(w, 400)
		return
	}
	if s.store.Append(r.Context(), store.Event{Type: "agent." + in.Action, NodeID: n.ID, Actor: "device:" + n.ID}) != nil {
		deny(w, 503)
		return
	}
	respond(w, 200, map[string]bool{"recorded": true})
}
