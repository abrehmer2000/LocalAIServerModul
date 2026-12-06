// Package tunnel routes inference through authenticated, agent-initiated HTTPS requests.
// Payloads exist only in memory. Jobs are never retried after delivery.
package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"localaiserver/internal/management"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// ErrCapacity is returned by the transport when a node already has its maximum number of in-flight jobs.
// It signals local saturation, not a node failure; callers should not count it against the node's health.
var ErrCapacity = errors.New("tunnel capacity exhausted")

// DefaultNodeLimit is the per-node job limit used until SetCapacity is called.
const DefaultNodeLimit = 128

// Task is one inference request handed to an agent. Path is restricted to AllowedPath.
type Task struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Affinity string `json:"affinity,omitempty"`
	// KeepAlive is the requested minimum time in seconds the on-demand engine stays loaded; 0 = none,
	// management.KeepAliveUnload = unload it after this task.
	KeepAlive int `json:"keep_alive,omitempty"`
	// LoadDeadline is the seconds the gateway still waits for the answer; 0 = unknown (older gateway).
	LoadDeadline int    `json:"load_deadline,omitempty"`
	Body         []byte `json:"body"`
}

// AllowedPath reports whether p is an endpoint an agent may serve.
func AllowedPath(p string) bool {
	return p == "/v1/chat/completions" || p == "/v1/messages" || p == "/v1/completions" || p == "/v1/embeddings" ||
		p == management.LoadPath
}

// ValidAffinity accepts an empty key or at most 64 hex characters.
func ValidAffinity(a string) bool {
	if len(a) > 64 {
		return false
	}
	for _, c := range a {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// Valid checks the fields an agent or broker must not accept unvalidated.
func (t Task) Valid() bool { return AllowedPath(t.Path) && ValidAffinity(t.Affinity) }

type job struct {
	task      Task
	node      string
	ctx       context.Context
	cancel    context.CancelFunc
	response  chan *http.Response
	reader    *io.PipeReader
	writer    *io.PipeWriter
	claimed   bool
	delivered bool
}

// Broker relays HTTP requests to agents over their outbound poll connections.
type Broker struct {
	mu     sync.Mutex
	jobs   map[string]*job
	queues map[string]chan *job
	seen   map[string]time.Time
	limits map[string]int
}

// SetCapacity sets the maximum number of in-flight jobs for a node (n <= 0 restores the default).
func (b *Broker) SetCapacity(node string, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 {
		delete(b.limits, node)
		return
	}
	b.limits[node] = n
}

// New returns a running Broker.
func New() *Broker {
	return &Broker{jobs: map[string]*job{}, queues: map[string]chan *job{}, seen: map[string]time.Time{}, limits: map[string]int{}}
}
func (b *Broker) queue(id string) chan *job {
	q := b.queues[id]
	if q == nil {
		q = make(chan *job, 4096)
		b.queues[id] = q
	}
	return q
}

type transport struct {
	broker *Broker
	node   string
}

// Transport returns a RoundTripper that sends requests through node's tunnel.
func (b *Broker) Transport(node string) http.RoundTripper { return &transport{b, node} }

// enqueue admits j under the per-node in-flight limit and hands it to the node's queue without blocking.
func (b *Broker) enqueue(node string, j *job) error {
	b.mu.Lock()
	limit := DefaultNodeLimit
	if l := b.limits[node]; l > 0 {
		limit = l
	}
	inflight := 0
	for _, o := range b.jobs {
		if o.node == node {
			inflight++
		}
	}
	if inflight >= limit {
		b.mu.Unlock()
		return ErrCapacity
	}
	q := b.queue(node)
	b.jobs[j.task.ID] = j
	select {
	case q <- j:
	default:
		delete(b.jobs, j.task.ID)
		j.task.Body = nil
		b.mu.Unlock()
		return ErrCapacity
	}
	b.mu.Unlock()
	return nil
}

// keepAlive reads the gateway's keep-alive header; anything but a positive number of seconds or KeepAliveUnload is none.
func keepAlive(h http.Header) int {
	n, err := strconv.Atoi(h.Get(management.KeepAliveHeader))
	if n == management.KeepAliveUnload {
		return n
	}
	if err != nil || n <= 0 {
		return 0
	}
	return min(n, management.MaxKeepAliveSeconds)
}

// loadDeadline reads the gateway's load-deadline header; anything but a positive number is none.
func loadDeadline(h http.Header) int {
	n, err := strconv.Atoi(h.Get(management.LoadDeadlineHeader))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// RoundTrip queues req for the node and waits for its response headers.
func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(io.LimitReader(req.Body, 16<<20+1))
	req.Body.Close()
	if err != nil {
		return nil, ErrInvalidRequest
	}
	if len(body) > 16<<20 {
		return nil, ErrRequestTooLarge
	}
	path := req.URL.Path
	affinity := req.Header.Get(management.AffinityHeader)
	if !AllowedPath(path) || !ValidAffinity(affinity) {
		return nil, ErrInvalidRequest
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(req.Context())
	j := &job{
		task: Task{ID: hex.EncodeToString(random[:]), Path: path, Affinity: affinity, KeepAlive: keepAlive(req.Header),
			LoadDeadline: loadDeadline(req.Header), Body: body},
		node:     t.node,
		ctx:      ctx,
		cancel:   cancel,
		response: make(chan *http.Response, 1),
	}
	j.reader, j.writer = io.Pipe()
	b := t.broker
	if err = b.enqueue(t.node, j); err != nil {
		cancel()
		return nil, err
	}
	go func() {
		<-ctx.Done()
		j.reader.CloseWithError(ctx.Err())
		j.writer.CloseWithError(ctx.Err())
		b.mu.Lock()
		delete(b.jobs, j.task.ID)
		j.task.Body = nil
		b.mu.Unlock()
	}()
	select {
	case resp := <-j.response:
		resp.Request = req
		resp.Body = &bodyCloser{ReadCloser: j.reader, cancel: cancel}
		return resp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type bodyCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

// Close cancels the job together with closing the body.
func (b *bodyCloser) Close() error { b.cancel(); return b.ReadCloser.Close() }

// Poll blocks until a task is available for node or ctx ends.
func (b *Broker) Poll(ctx context.Context, node string) (Task, error) {
	b.mu.Lock()
	q := b.queue(node)
	b.seen[node] = time.Now()
	b.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return Task{}, ctx.Err()
		case j := <-q:
			b.mu.Lock()
			valid := j.ctx.Err() == nil && !j.claimed
			var task Task
			if valid {
				// No deadline for the response headers here: llama-server sends them only
				// after prompt processing (and, without streaming, after the whole answer),
				// which can take minutes on CPU. A vanished agent is handled by CancelNode
				// on lease expiry; the request itself is bounded by timeout_seconds.
				j.claimed = true
				task = j.task
				j.task.Body = nil
			}
			b.mu.Unlock()
			if valid {
				return task, nil
			}
		}
	}
}

// Context enforces ownership; an agent cannot read or complete another node's job.
func (b *Broker) Context(node, id string) (context.Context, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	j := b.jobs[id]
	if j == nil || j.node != node || !j.claimed {
		return nil, false
	}
	return j.ctx, true
}

// Deliver streams the agent response for the claimed job id back to the waiting request.
func (b *Broker) Deliver(ctx context.Context, node, id string, status int, contentType string, body io.Reader) error {
	if status < 100 || status > 599 {
		return errors.New("invalid response status")
	}
	b.mu.Lock()
	j := b.jobs[id]
	if j == nil || j.node != node || !j.claimed || j.delivered || j.ctx.Err() != nil {
		b.mu.Unlock()
		return errors.New("unknown job")
	}
	j.delivered = true
	b.mu.Unlock()
	resp := &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}}
	select {
	case j.response <- resp:
	case <-j.ctx.Done():
		return j.ctx.Err()
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			j.writer.CloseWithError(ctx.Err())
		case <-done:
		}
	}()
	_, err := io.Copy(j.writer, io.LimitReader(body, 128<<20))
	j.writer.CloseWithError(err)
	return err
}

// CancelNode fails all pending and claimed jobs of node.
func (b *Broker) CancelNode(node string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, j := range b.jobs {
		if j.node == node {
			j.cancel()
		}
	}
}

// Close cancels all outstanding jobs.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, j := range b.jobs {
		j.cancel()
	}
}

// PollTimeout is the long-poll duration the control endpoint grants one Poll call.
const PollTimeout = 15 * time.Second

// Online reports whether node polled within the last 20 seconds.
func (b *Broker) Online(node string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Since(b.seen[node]) < 20*time.Second
}

// Client-side request errors of the transport. Like ErrCapacity they say nothing about the
// node's health; the gateway maps them to 413 / 400 and releases the node neutrally.
var (
	ErrRequestTooLarge = errors.New("tunnel request body too large")
	ErrInvalidRequest  = errors.New("tunnel path or affinity not allowed")
)
