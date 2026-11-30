// Package pool selects a model replica without exceeding its configured capacity.
package pool

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"localaiserver/internal/config"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type Node struct {
	Config      config.Node
	Client      *http.Client
	active      int
	failedUntil time.Time
	dynamic     bool
	ready       bool
	leaseUntil  time.Time
	authorized  func() bool
	ctxPerSlot  int // 0 = unknown
	grant       int // administrator-granted capacity of a dynamic node; 0 = no clamp
}
type Pool struct {
	mu       sync.Mutex
	nodes    []*Node
	cursor   int
	queues   map[string]*modelQueue
	maxQueue int
	maxWait  time.Duration
}

// Fallback queue limits used only when SetQueueLimits is given zero values; the real
// defaults live in config.Load.
const (
	fallbackMaxQueue = 256
	fallbackMaxWait  = 120 * time.Second
)

func New(configs []config.Node) (*Pool, error) {
	p := &Pool{queues: map[string]*modelQueue{}, maxQueue: fallbackMaxQueue, maxWait: fallbackMaxWait}
	for _, c := range configs {
		tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
		if c.CAFile != "" {
			pem, err := os.ReadFile(c.CAFile)
			if err != nil {
				return nil, err
			}
			roots, err := x509.SystemCertPool()
			if err != nil {
				roots = x509.NewCertPool()
			}
			if !roots.AppendCertsFromPEM(pem) {
				return nil, errors.New("invalid node CA file")
			}
			tlsConfig.RootCAs = roots
		}
		transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext, TLSClientConfig: tlsConfig, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 0, MaxIdleConnsPerHost: c.Capacity, MaxConnsPerHost: c.Capacity, IdleConnTimeout: 60 * time.Second, DisableCompression: true}
		p.nodes = append(p.nodes, &Node{Config: c, Client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
	}
	return p, nil
}
func (p *Pool) Has(model string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.Model == model {
			return true
		}
	}
	return false
}
func (p *Pool) Models() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, n := range p.nodes {
		if !seen[n.Config.Model] {
			out = append(out, n.Config.Model)
			seen[n.Config.Model] = true
		}
	}
	return out
}
func (p *Pool) Acquire(model string) (*Node, func(bool)) {
	return p.acquire(model, "")
}

// AcquireID reserves a specific server for a setup test with the same capacity,
// revocation and health checks used for normal inference.
func (p *Pool) AcquireID(id string) (*Node, func(bool)) {
	return p.acquire("", id)
}
func (p *Pool) acquire(model, id string) (*Node, func(bool)) {
	allowed := p.authorizedSnapshot()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pickLocked(model, id, allowed)
}

// authorizedSnapshot evaluates dynamic-node authorization without holding the pool lock.
func (p *Pool) authorizedSnapshot() map[*Node]bool {
	p.mu.Lock()
	snapshot := append([]*Node(nil), p.nodes...)
	p.mu.Unlock()
	allowed := map[*Node]bool{}
	for _, n := range snapshot {
		if n.dynamic {
			allowed[n] = n.authorized()
		}
	}
	return allowed
}

// pickLocked reserves a slot; p.mu must be held.
func (p *Pool) pickLocked(model, id string, allowed map[*Node]bool) (*Node, func(bool)) {
	best := -1
	for i := 0; i < len(p.nodes); i++ {
		j := (p.cursor + i) % len(p.nodes)
		n := p.nodes[j]
		if (id == "" && n.Config.Model != model) || (id != "" && n.Config.ID != id) || (n.dynamic && (!n.ready || !time.Now().Before(n.leaseUntil) || !allowed[n])) || n.active >= n.Config.Capacity || time.Now().Before(n.failedUntil) {
			continue
		}
		if best < 0 || n.active*p.nodes[best].Config.Capacity < p.nodes[best].active*n.Config.Capacity {
			best = j
		}
	}
	if best < 0 {
		return nil, nil
	}
	n := p.nodes[best]
	n.active++
	p.cursor = (best + 1) % len(p.nodes)
	var once sync.Once
	return n, func(failed bool) {
		once.Do(func() {
			p.mu.Lock()
			n.active--
			if failed {
				n.failedUntil = time.Now().Add(5 * time.Second)
			}
			p.mu.Unlock()
			p.dispatch(n.Config.Model)
		})
	}
}
func (n *Node) Endpoint() string {
	return n.EndpointPath("/v1/chat/completions")
}

// EndpointPath returns the upstream URL for an API path such as "/v1/messages".
func (n *Node) EndpointPath(path string) string {
	return strings.TrimRight(n.Config.URL, "/") + path
}

// Observe records a completed request on node id for speed-aware routing.
// Implemented in wave 2 (routing); until then it is a no-op.
func (p *Pool) Observe(id string, completionTokens int, elapsed time.Duration) {}

// SetCapacity applies the slot count and per-slot context reported by a dynamic node.
// Non-positive slots are ignored so an unknown report never disables a node.
// Slots above the node's grant are clamped. It returns the capacity before and after and
// whether a node with this ID exists.
func (p *Pool) SetCapacity(id string, slots, ctxPerSlot int) (oldCap, newCap int, ok bool) {
	p.mu.Lock()
	model, found := "", false
	for _, n := range p.nodes {
		if n.Config.ID == id {
			oldCap = n.Config.Capacity
			if slots > 0 {
				if n.grant > 0 && slots > n.grant {
					slots = n.grant // never exceed the administrator-granted capacity
				}
				n.Config.Capacity = slots
			}
			newCap = n.Config.Capacity
			if ctxPerSlot > 0 {
				n.ctxPerSlot = ctxPerSlot
			}
			model, found = n.Config.Model, true
			break
		}
	}
	p.mu.Unlock()
	if found {
		p.dispatch(model) // a capacity increase may free slots for queued requests
	}
	return oldCap, newCap, found
}
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		n.Client.CloseIdleConnections()
	}
}

// AddDynamic registers an authenticated node as unavailable until its first heartbeat.
func (p *Pool) AddDynamic(c config.Node, clientTLS *tls.Config, authorized func() bool) error {
	temporary, err := New([]config.Node{c})
	if err != nil {
		return err
	}
	n := temporary.nodes[0]
	n.Client.Transport.(*http.Transport).TLSClientConfig = clientTLS.Clone()
	n.dynamic = true
	n.grant = c.Capacity // New sized the transport (MaxConnsPerHost) from this grant
	n.authorized = authorized
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, other := range p.nodes {
		if other.Config.ID == c.ID {
			n.Client.CloseIdleConnections()
			return errors.New("node ID already registered")
		}
		if other.Config.Model == c.Model && other.Config.Revision != c.Revision {
			n.Client.CloseIdleConnections()
			return errors.New("model revision conflict")
		}
	}
	p.nodes = append(p.nodes, n)
	return nil
}
func (p *Pool) CheckDescriptor(c config.Node) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.ID == c.ID {
			return errors.New("node ID already registered")
		}
		if n.Config.Model == c.Model && n.Config.Revision != c.Revision {
			return errors.New("model revision conflict")
		}
	}
	return nil
}
func (p *Pool) Heartbeat(id string, ready bool, ttl time.Duration) {
	p.mu.Lock()
	model := ""
	for _, n := range p.nodes {
		if n.Config.ID == id && n.dynamic {
			n.ready = ready
			n.leaseUntil = time.Now().Add(ttl)
			model = n.Config.Model
			break
		}
	}
	p.mu.Unlock()
	if ready && model != "" {
		p.dispatch(model)
	}
}

type Status struct {
	ID         string `json:"id"`
	Model      string `json:"model"`
	Capacity   int    `json:"capacity"`
	Active     int    `json:"active"`
	State      string `json:"state"`
	CtxPerSlot int    `json:"ctx_per_slot,omitempty"`
	Queued     int    `json:"queued"` // requests waiting for this node's model (same value for all nodes of a model; do not sum)
	// TokensPerSecond is the node's measured generation speed (moving average), 0 = unknown.
	TokensPerSecond float64 `json:"tokens_per_second,omitempty"`
}

// Snapshot intentionally omits private addresses, credentials and certificate material.
func (p *Pool) Snapshot() []Status {
	p.mu.Lock()
	out := make([]Status, 0, len(p.nodes))
	nodes := append([]*Node(nil), p.nodes...)
	for _, n := range nodes {
		state := "configured"
		if n.dynamic {
			state = "unavailable"
			if n.ready && time.Now().Before(n.leaseUntil) && !time.Now().Before(n.failedUntil) {
				state = "ready"
			}
		}
		out = append(out, Status{ID: n.Config.ID, Model: n.Config.Model, Capacity: n.Config.Capacity, Active: n.active, State: state, CtxPerSlot: n.ctxPerSlot, Queued: p.queuedLocked(n.Config.Model)})
	}
	p.mu.Unlock()
	for i, n := range nodes {
		if n.dynamic && !n.authorized() {
			out[i].State = "unavailable"
		}
	}
	return out
}

// SetTransport replaces direct dialing for an enrolled outbound agent.
func (p *Pool) SetTransport(id string, transport http.RoundTripper) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.ID == id {
			n.Client.CloseIdleConnections()
			n.Client.Transport = transport
			return
		}
	}
}
