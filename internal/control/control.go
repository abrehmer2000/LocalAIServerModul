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
	config      config.Config
	gatewayCert *x509.Certificate
	reports     map[string]management.Report
	broker      *tunnel.Broker
	store       *store.Store
	pool        *pool.Pool
	authority   *pki.Authority
	clientTLS   *tls.Config
	mu          sync.Mutex
	states      map[string]bool
	seen        map[string]time.Time
	warned      map[string]bool
	rev         revocations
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
	roots, err := pki.Roots(a.PEM)
	if err != nil {
		return nil, err
	}
	if cert.Subject.CommonName != pki.GatewayIdentity {
		return nil, errors.New("gateway TLS certificate must use installation gateway identity")
	}
	if _, err = cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil, err
	}
	s := &Service{
		config:      c,
		gatewayCert: cert,
		reports:     map[string]management.Report{},
		broker:      tunnel.New(),
		store:       store,
		pool:        p,
		authority:   a,
		states:      map[string]bool{},
		seen:        map[string]time.Time{},
		warned:      map[string]bool{},
		clientTLS:   &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ClientCAs: roots, Certificates: []tls.Certificate{pair}},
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
	n, cert, err := s.store.Join(r.Context(), TokenHash(req.Token), func(n config.Node) (string, string, error) {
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

// heartbeat holds s.mu across the store writes so one node's audit events keep report order.
func (s *Service) heartbeat(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, _, err := s.authenticate(r)
	if err != nil {
		deny(w, 401)
		return
	}
	var h management.Heartbeat
	if err = decodeAgent(w, r, &h); err != nil {
		deny(w, 400)
		return
	}
	if h.Report != nil {
		if status := s.applyReport(r.Context(), n, h.Report); status != 0 {
			deny(w, status)
			return
		}
	}
	if !s.applyReadiness(r.Context(), n, h.Ready) {
		deny(w, 503)
		return
	}
	s.respondPlan(w, r, n)
}

// applyReport validates and stores a report and returns 0, or the HTTP status to reject with.
func (s *Service) applyReport(ctx context.Context, n config.Node, rep *management.Report) int {
	s.normalizeReport(n.ID, rep)
	if !validReport(*rep) {
		return 400
	}
	old := s.reports[n.ID]
	if old.State != rep.State || old.Generation != rep.Generation || old.Error != rep.Error {
		e := store.Event{Type: "model.state_changed", NodeID: n.ID, Actor: "device:" + n.ID, Outcome: rep.State, Revision: rep.Generation}
		if s.store.Append(ctx, e) != nil {
			return 503
		}
	}
	s.reports[n.ID] = *rep
	if rep.State == management.StateRunning && rep.Slots > 0 && !s.applyCapacity(ctx, n.ID, rep) {
		return 503
	}
	return 0
}

// applyCapacity applies the measured engine profile and reports false if the audit write failed.
func (s *Service) applyCapacity(ctx context.Context, id string, rep *management.Report) bool {
	old, now, ok := s.pool.SetCapacity(id, rep.Slots, rep.CtxPerSlot)
	if ok {
		s.broker.SetCapacity(id, now)
	}
	if !ok || old == now {
		return true
	}
	slog.Info("node capacity changed", "node", id, "old_slots", old, "new_slots", now)
	e := store.Event{Type: "node.capacity_changed", NodeID: id, Actor: "device:" + id, Outcome: "slots=" + strconv.Itoa(now)}
	return s.store.Append(ctx, e) == nil
}

// applyReadiness records readiness changes and the lease; it reports false if the audit write failed.
func (s *Service) applyReadiness(ctx context.Context, n config.Node, ready bool) bool {
	if n.Connection == "outbound" {
		ready = ready && s.broker.Online(n.ID)
	}
	previous, known := s.states[n.ID]
	if !known || previous != ready {
		outcome := "unready"
		if ready {
			outcome = "ready"
		}
		e := store.Event{Type: "node.readiness_changed", NodeID: n.ID, Actor: "device:" + n.ID, Outcome: outcome}
		if s.store.Append(ctx, e) != nil {
			return false
		}
		s.states[n.ID] = ready
	}
	s.seen[n.ID] = time.Now()
	s.pool.Heartbeat(n.ID, ready, Lease)
	return true
}

func (s *Service) respondPlan(w http.ResponseWriter, r *http.Request, n config.Node) {
	plan, _ := s.store.Plan(r.Context(), n.ID)
	respond(w, 200, management.HeartbeatResponse{Lease: int(Lease / time.Second), Plan: plan})
}

// normalizeReport maps codes this gateway does not know (from a newer agent) to fixed values;
// all size and range bounds stay strict in validReport.
func (s *Service) normalizeReport(id string, rep *management.Report) {
	unknown := 0
	if !management.ValidState(rep.State) {
		unknown = len(rep.State)
		rep.State = stateUnknown
	}
	if !management.ValidError(rep.Error) {
		unknown = len(rep.Error)
		rep.Error = errorUnknown
	}
	if unknown > 0 && !s.warned[id] {
		s.warned[id] = true
		slog.Warn("agent report has unknown code", "node", id, "code_length", unknown)
	}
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
