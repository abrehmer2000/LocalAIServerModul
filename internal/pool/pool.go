// Package pool selects a model replica without exceeding its configured capacity.
package pool

import (
	"container/list"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"localaiserver/internal/config"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Node is one engine endpoint with its capacity, health and measured speed.
type Node struct {
	Config      config.Node
	Client      *http.Client
	active      int
	failedUntil time.Time
	dynamic     bool
	ready       bool
	leaseUntil  time.Time
	authorized  func() Auth
	ctxPerSlot  int     // 0 = unknown
	vision      bool    // the node reported a multimodal projector
	engine      Engine  // what the agent last reported about its engine process
	grant       int     // administrator-granted capacity of a dynamic node; 0 = no clamp
	tps         float64 // EWMA of generation tokens/s; 0 = unknown
	// Health of statically configured nodes: after unhealthyAfter consecutive failures the
	// node is skipped for unhealthyCooldown (failedUntil), then one probe request may use
	// it (half-open); a success resets the counter.
	consecFails int
	probing     bool
}

// Pool tracks the nodes and queues requests per model; see ARCHITECTURE.md, queue algorithm.
type Pool struct {
	mu       sync.Mutex
	nodes    []*Node
	cursor   int
	queues   map[string]*modelQueue
	maxQueue int
	// maxPerKey is the per-API-key waiter bound; 0 = derived from maxQueue (keyLimitLocked).
	maxPerKey int
	maxWait   time.Duration
	aff       *affinityLRU
	// revoked maps the IDs of keys dropped by DropKey to the drop time; AcquireWait refuses them, which
	// closes the race of a request authenticated before the revocation but queued after it. Entries
	// expire after revokedTTL (longer than any request lives before queueing) so the map stays bounded.
	// It needs no persistence: after a restart the key ring no longer knows a revoked key.
	revoked map[string]time.Time
}

// Fallback queue limits used only when SetQueueLimits is given zero values; the real
// defaults live in config.Load.
const (
	fallbackMaxQueue = 256
	fallbackMaxWait  = 120 * time.Second
)

// Outcome is how a finished request reflects on its node. The pool alone applies the health
// policy (ARCHITECTURE.md, Knotengesundheit); the gateway only classifies.
type Outcome int

const (
	// OutcomeOK resets the node's consecutive-failure counter.
	OutcomeOK Outcome = iota
	// OutcomeNeutral neither counts for nor against the node, and keeps a half-open probe half-open.
	OutcomeNeutral
	// OutcomeFailure (transport error, stall, upstream 5xx) counts toward backing the node off.
	OutcomeFailure
)

// Auth is the answer of a dynamic node's authorization check. The zero value is Unknown so
// a missing answer never grants.
type Auth int

const (
	// AuthUnknown means the lookup failed or timed out: do not grant, but do not fail
	// queued waiters either (the revocation state is merely not known right now).
	AuthUnknown Auth = iota
	// AuthYes grants the node.
	AuthYes
	// AuthRevoked means the central withdrew the grant; the node is removed.
	AuthRevoked
)

const (
	failBackoff       = 5 * time.Second  // skip of a dynamic node after unhealthyAfter failures
	unhealthyAfter    = 3                // consecutive failures that mark a node unavailable
	unhealthyCooldown = 30 * time.Second // skip time of an unavailable static node before one probe
	authRetry         = time.Second      // re-check interval while authorization is unknown
)

// maxConnsPerNode is the transport's hard connection backstop. It is the upper bound of any
// grant, so raising a grant at runtime needs no new transport; the queue enforces the grant.
const maxConnsPerNode = 128

// revokedTTL bounds how long a dropped key stays refused; it exceeds the longest body read before queueing.
const revokedTTL = time.Hour

// New builds a Pool from the static node configs.
func New(configs []config.Node) (*Pool, error) {
	p := &Pool{
		queues:   map[string]*modelQueue{},
		revoked:  map[string]time.Time{},
		maxQueue: fallbackMaxQueue,
		maxWait:  fallbackMaxWait,
		aff:      newAffinityLRU(affinityCapacity),
	}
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
		transport := &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSClientConfig:       tlsConfig,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 0,
			MaxIdleConnsPerHost:   c.Capacity,
			MaxConnsPerHost:       maxConnsPerNode,
			IdleConnTimeout:       60 * time.Second,
			DisableCompression:    true,
		}
		p.nodes = append(p.nodes, &Node{Config: c, Client: &http.Client{Transport: transport, CheckRedirect: noRedirect}})
	}
	return p, nil
}

// Has reports whether any node serves model.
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

// IsEmbedding reports whether a node serving model is configured as embedding server.
func (p *Pool) IsEmbedding(model string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.Model == model && n.Config.Embedding {
			return true
		}
	}
	return false
}

// SetVision records whether a dynamic node can take image input (its agent found a projector).
func (p *Pool) SetVision(id string, vision bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.ID == id {
			n.vision = vision
		}
	}
}

// Engine is the engine state a dynamic node reported; Size and SizeVRAM are bytes (0 = unknown).
type Engine struct {
	Running  bool
	Size     int64
	SizeVRAM int64
	UnloadAt int64 // Unix seconds of the planned idle unload of an on-demand engine, 0 = none
}

// SetEngine records the engine state of a dynamic node (standby and stopped engines are not running).
func (p *Pool) SetEngine(id string, e Engine) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.ID == id {
			n.engine = e
		}
	}
}

// HasVision reports whether a ready node serving model can take image input.
func (p *Pool) HasVision(model string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.Model == model && n.vision && n.dynamic && n.ready && time.Now().Before(n.leaseUntil) {
			return true
		}
	}
	return false
}

// KnowsVision reports whether any node of model, ready or not, has reported image support. The flag
// is kept across restarts until the node is removed or reports a running engine without vision.
func (p *Pool) KnowsVision(model string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.knowsVisionLocked(model)
}

func (p *Pool) knowsVisionLocked(model string) bool {
	for _, n := range p.nodes {
		if n.Config.Model == model && n.vision {
			return true
		}
	}
	return false
}

// Models returns the distinct model names served by the nodes.
func (p *Pool) Models() []string {
	p.mu.Lock()
	snapshot := append([]*Node(nil), p.nodes...)
	p.mu.Unlock()
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, n := range snapshot {
		// A revoked device stays registered until the next dispatch removes it; clients must not pick its model meanwhile.
		if n.dynamic && n.authorized() == AuthRevoked {
			continue
		}
		if !seen[n.Config.Model] {
			out = append(out, n.Config.Model)
			seen[n.Config.Model] = true
		}
	}
	return out
}

// AcquireID reserves a specific server for a setup test with the same capacity,
// revocation and health checks used for normal inference.
func (p *Pool) AcquireID(id string) (*Node, func(Outcome)) {
	allowed := p.authorizedSnapshot("", id)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pickLocked("", id, allowed, Request{}, nil)
}

// authorizedSnapshot evaluates authorization of the dynamic nodes of one model (or of the
// single node id) without holding the pool lock; other models are never queried.
func (p *Pool) authorizedSnapshot(model, id string) map[*Node]Auth {
	p.mu.Lock()
	snapshot := append([]*Node(nil), p.nodes...)
	p.mu.Unlock()
	allowed := map[*Node]Auth{}
	for _, n := range snapshot {
		if n.dynamic && ((id == "" && n.Config.Model == model) || (id != "" && n.Config.ID == id)) {
			allowed[n] = n.authorized()
		}
	}
	return allowed
}

// pickLocked reserves a slot; p.mu must be held. Among nodes of the model with a free slot
// that can hold req.PromptTokens it prefers the remembered affinity node, then the node
// with the highest expected throughput share (tps * free fraction). It never chooses a
// node in excl (nil = no exclusion).
func (p *Pool) pickLocked(model, id string, allowed map[*Node]Auth, req Request, excl map[*Node]bool) (*Node, func(Outcome)) {
	cands := p.candidatesLocked(model, id, allowed, req, excl)
	if len(cands) == 0 {
		return nil, nil
	}
	best := -1
	if id == "" && req.Affinity != "" {
		best = p.affinityPickLocked(req.Affinity, cands)
	}
	if best < 0 {
		best = p.bestScoreLocked(model, cands)
	}
	n := p.nodes[best]
	n.active++
	isProbe := false
	if n.consecFails >= unhealthyAfter {
		n.probing = true // half-open: exactly one probe request
		isProbe = true
	}
	if id == "" && req.Affinity != "" {
		p.aff.put(req.Affinity, n.Config.ID)
	}
	p.cursor = (best + 1) % len(p.nodes)
	var once sync.Once
	return n, func(o Outcome) {
		once.Do(func() {
			p.mu.Lock()
			n.active--
			if isProbe {
				n.probing = false // only the probe's release ends the half-open state
			}
			switch o {
			case OutcomeOK:
				n.consecFails = 0
			case OutcomeFailure:
				n.consecFails++
				if n.consecFails >= unhealthyAfter {
					if n.dynamic {
						n.failedUntil = time.Now().Add(failBackoff)
					} else {
						n.failedUntil = time.Now().Add(unhealthyCooldown)
					}
				}
			}
			p.mu.Unlock()
			p.dispatch(n.Config.Model)
		})
	}
}

// candidatesLocked returns the indexes of usable nodes in cursor order; p.mu must be held.
func (p *Pool) candidatesLocked(model, id string, allowed map[*Node]Auth, req Request, excl map[*Node]bool) []int {
	now := time.Now()
	var cands []int
	for i := 0; i < len(p.nodes); i++ {
		j := (p.cursor + i) % len(p.nodes)
		n := p.nodes[j]
		matches := n.Config.Model == model
		if id != "" {
			matches = n.Config.ID == id
		}
		if matches && n.usableLocked(now, allowed) && n.fits(req.PromptTokens) && (!req.NeedVision || n.vision) && !excl[n] {
			cands = append(cands, j)
		}
	}
	return cands
}

// affinityPickLocked returns the remembered node of key among cands, or -1; p.mu must be held.
func (p *Pool) affinityPickLocked(key string, cands []int) int {
	want, ok := p.aff.get(key)
	if !ok {
		return -1
	}
	for _, j := range cands {
		if p.nodes[j].Config.ID == want && p.nodes[j].runningLocked() {
			return j // a standby affinity node would force a cold start; the score pick prefers running ones
		}
	}
	return -1
}

// bestScoreLocked picks the candidate with the highest tps times free fraction; the first wins ties so the
// cursor order rotates load. p.mu must be held.
func (p *Pool) bestScoreLocked(model string, cands []int) int {
	def := p.defaultTPSLocked(model)
	best, bestScore := -1, -1.0
	for _, j := range cands {
		n := p.nodes[j]
		t := n.tps
		if t <= 0 {
			t = def
		}
		sc := t * float64(n.Config.Capacity-n.active) / float64(n.Config.Capacity)
		if !n.runningLocked() {
			sc *= standbyPenalty // a cold start costs far more than a slower, loaded node
		}
		if sc > bestScore {
			best, bestScore = j, sc
		}
	}
	return best
}

// standbyPenalty scales the score of an agent node whose engine is not running (on-demand standby).
const standbyPenalty = 0.001

// runningLocked reports whether the node can answer without a cold start; static nodes always can.
func (n *Node) runningLocked() bool { return !n.dynamic || n.engine.Running }

// usableLocked reports whether the node may take a request now: dynamic nodes must be
// ready, leased and authorized; the node needs a free slot, no active failure back-off
// and, when half-open, no probe already in flight. p.mu must be held.
func (n *Node) usableLocked(now time.Time, allowed map[*Node]Auth) bool {
	if n.dynamic && (!n.ready || !now.Before(n.leaseUntil) || allowed[n] != AuthYes) {
		return false
	}
	return n.active < n.Config.Capacity && !now.Before(n.failedUntil) && !n.probing
}

// unhealthyLocked reports whether a static node has failed unhealthyAfter times in a row.
func (n *Node) unhealthyLocked() bool { return !n.dynamic && n.consecFails >= unhealthyAfter }

// Agent reports whether the node is an enrolled KI-Basis agent (as opposed to a statically
// configured or external engine). Agent-only headers must not be sent to other nodes.
func (n *Node) Agent() bool { return n.dynamic }

// Endpoint returns the base URL of the node.
func (n *Node) Endpoint() string {
	return n.EndpointPath("/v1/chat/completions")
}

// EndpointPath returns the upstream URL for an API path such as "/v1/messages".
func (n *Node) EndpointPath(path string) string {
	return strings.TrimRight(n.Config.URL, "/") + path
}

// fits reports whether a prompt of the given estimated size can fit one slot; unknown
// sizes (0) always fit.
func (n *Node) fits(promptTokens int) bool {
	return promptTokens <= 0 || n.ctxPerSlot <= 0 || promptTokens <= n.ctxPerSlot
}

// defaultTPSLocked is the median measured speed of the model's nodes, or 1 if none is known.
func (p *Pool) defaultTPSLocked(model string) float64 {
	var known []float64
	for _, n := range p.nodes {
		if n.Config.Model == model && n.tps > 0 {
			known = append(known, n.tps)
		}
	}
	if len(known) == 0 {
		return 1
	}
	sort.Float64s(known)
	if len(known)%2 == 1 {
		return known[len(known)/2]
	}
	return (known[len(known)/2-1] + known[len(known)/2]) / 2
}

const (
	tpsAlpha         = 0.2
	minObserveToks   = 8
	affinityCapacity = 4096
)

// Observe records a completed request on node id and updates its tokens/s moving average
// (alpha 0.2). Samples under 8 tokens or without positive elapsed time are ignored.
func (p *Pool) Observe(id string, completionTokens int, elapsed time.Duration) {
	if completionTokens < minObserveToks || elapsed <= 0 {
		return
	}
	sample := float64(completionTokens) / elapsed.Seconds()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if n.Config.ID == id {
			if n.tps <= 0 {
				n.tps = sample
			} else {
				n.tps = tpsAlpha*sample + (1-tpsAlpha)*n.tps
			}
			return
		}
	}
}

// affinityLRU maps a conversation-prefix hash to the node that last served it. Not
// goroutine-safe; guarded by Pool.mu.
type affinityLRU struct {
	max int
	ll  *list.List
	m   map[string]*list.Element
}
type affEntry struct{ key, node string }

func newAffinityLRU(max int) *affinityLRU {
	return &affinityLRU{max: max, ll: list.New(), m: map[string]*list.Element{}}
}
func (a *affinityLRU) get(k string) (string, bool) {
	if e, ok := a.m[k]; ok {
		a.ll.MoveToFront(e)
		return e.Value.(*affEntry).node, true
	}
	return "", false
}
func (a *affinityLRU) put(k, node string) {
	if e, ok := a.m[k]; ok {
		e.Value.(*affEntry).node = node
		a.ll.MoveToFront(e)
		return
	}
	a.m[k] = a.ll.PushFront(&affEntry{k, node})
	for a.ll.Len() > a.max {
		last := a.ll.Back()
		a.ll.Remove(last)
		delete(a.m, last.Value.(*affEntry).key)
	}
}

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
	if found && ctxPerSlot > 0 {
		p.failUnfitLocked(model) // a shrunken context may leave queued prompts unservable
	}
	p.mu.Unlock()
	if found {
		p.dispatch(model) // a capacity increase may free slots for queued requests
	}
	return oldCap, newCap, found
}

// SetGrant changes the administrator grant of a dynamic node and clamps its capacity at once.
// A raised grant takes effect when the node next reports more slots. It reports whether the node exists.
func (p *Pool) SetGrant(id string, grant int) (newCap int, ok bool) {
	p.mu.Lock()
	model := ""
	for _, n := range p.nodes {
		if n.Config.ID == id {
			n.grant = grant
			n.Config.Capacity = min(n.Config.Capacity, grant)
			newCap, model, ok = n.Config.Capacity, n.Config.Model, true
			break
		}
	}
	p.mu.Unlock()
	if ok {
		p.dispatch(model)
	}
	return newCap, ok
}

// Close releases idle upstream connections of all nodes.
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		n.Client.CloseIdleConnections()
	}
}

// AddDynamic registers an authenticated node as unavailable until its first heartbeat.
func (p *Pool) AddDynamic(c config.Node, clientTLS *tls.Config, authorized func() Auth) error {
	temporary, err := New([]config.Node{c})
	if err != nil {
		return err
	}
	n := temporary.nodes[0]
	n.Client.Transport.(*http.Transport).TLSClientConfig = clientTLS.Clone()
	n.dynamic = true
	n.grant = c.Capacity
	n.authorized = authorized
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.checkDescriptorLocked(c); err != nil {
		n.Client.CloseIdleConnections()
		return err
	}
	p.nodes = append(p.nodes, n)
	return nil
}

// CheckDescriptor validates c as a dynamic node descriptor against the current pool.
func (p *Pool) CheckDescriptor(c config.Node) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checkDescriptorLocked(c)
}

func (p *Pool) checkDescriptorLocked(c config.Node) error {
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

// Heartbeat marks a dynamic node ready or not and renews its lease for ttl.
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
	if model != "" {
		p.dispatch(model) // ready: grant slots; not ready: fail waiters if no replica is left
	}
}

// Status is the externally visible snapshot of one node. Queued counts requests waiting for the
// node's model and has the same value for all nodes of a model, so it must not be summed.
// ConsecutiveFailures of 3 or more mark the node unavailable for 30 s, then half-open until one
// probe request succeeds.
type Status struct {
	ID         string `json:"id"`
	Model      string `json:"model"`
	Capacity   int    `json:"capacity"`
	Active     int    `json:"active"`
	State      string `json:"state"`
	CtxPerSlot int    `json:"ctx_per_slot,omitempty"`
	Queued     int    `json:"queued"`
	// TokensPerSecond is the node's measured generation speed (moving average), 0 = unknown.
	TokensPerSecond float64 `json:"tokens_per_second,omitempty"`
	// ConsecutiveFailures counts failed requests in a row.
	ConsecutiveFailures int `json:"consecutive_failures,omitempty"`
	// Running is false for a dynamic node whose engine is not up (on-demand standby); static nodes always run.
	Running  bool  `json:"running"`
	Size     int64 `json:"size,omitempty"`
	SizeVRAM int64 `json:"size_vram,omitempty"`
	UnloadAt int64 `json:"unload_at,omitempty"`
}

// Snapshot intentionally omits private addresses, credentials and certificate material.
func (p *Pool) Snapshot() []Status {
	p.mu.Lock()
	out := make([]Status, 0, len(p.nodes))
	nodes := append([]*Node(nil), p.nodes...)
	for _, n := range nodes {
		state := "configured"
		if n.unhealthyLocked() {
			state = "half-open"
			if now := time.Now(); now.Before(n.failedUntil) || n.probing {
				state = "unavailable"
			}
		}
		if n.dynamic {
			state = "unavailable"
			if n.ready && time.Now().Before(n.leaseUntil) && !time.Now().Before(n.failedUntil) {
				state = "ready"
			}
		}
		out = append(out, Status{
			ID: n.Config.ID, Model: n.Config.Model, Capacity: n.Config.Capacity, Active: n.active, State: state,
			CtxPerSlot: n.ctxPerSlot, Queued: p.queuedLocked(n.Config.Model),
			TokensPerSecond: n.tps, ConsecutiveFailures: n.consecFails,
			Running: !n.dynamic || n.engine.Running, Size: n.engine.Size, SizeVRAM: n.engine.SizeVRAM, UnloadAt: n.engine.UnloadAt,
		})
	}
	p.mu.Unlock()
	for i, n := range nodes {
		if n.dynamic && n.authorized() != AuthYes {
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

// noRedirect makes node clients return redirect responses instead of following them.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
