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
	Body     []byte `json:"body"`
}

// AllowedPath reports whether p is an endpoint an agent may serve.
func AllowedPath(p string) bool { return p == "/v1/chat/completions" || p == "/v1/messages" }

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
	idle      *time.Timer // fails a claimed job that never delivers a response
}
type Broker struct {
	mu     sync.Mutex
	jobs   map[string]*job
	queues map[string]chan *job
	seen   map[string]time.Time
	limits map[string]int
	// idleTimeout bounds how long a claimed job may wait for its response (default 2x PollTimeout).
	idleTimeout time.Duration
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

func New() *Broker {
	return &Broker{jobs: map[string]*job{}, queues: map[string]chan *job{}, seen: map[string]time.Time{}, limits: map[string]int{}, idleTimeout: 2 * PollTimeout}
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

func (b *Broker) Transport(node string) http.RoundTripper { return &transport{b, node} }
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
	j := &job{task: Task{ID: hex.EncodeToString(random[:]), Path: path, Affinity: affinity, Body: body}, node: t.node, ctx: ctx, cancel: cancel, response: make(chan *http.Response, 1)}
	j.reader, j.writer = io.Pipe()
	b := t.broker
	b.mu.Lock()
	limit := DefaultNodeLimit
	if l := b.limits[t.node]; l > 0 {
		limit = l
	}
	inflight := 0
	for _, o := range b.jobs {
		if o.node == t.node {
			inflight++
		}
	}
	if inflight >= limit {
		b.mu.Unlock()
		cancel()
		return nil, ErrCapacity
	}
	q := b.queue(t.node)
	b.jobs[j.task.ID] = j
	select {
	case q <- j:
	default:
		delete(b.jobs, j.task.ID)
		j.task.Body = nil
		b.mu.Unlock()
		cancel()
		return nil, ErrCapacity
	}
	b.mu.Unlock()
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

func (b *bodyCloser) Close() error { b.cancel(); return b.ReadCloser.Close() }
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
				j.claimed = true
				j.idle = time.AfterFunc(b.idleTimeout, func() {
					b.mu.Lock()
					stalled := !j.delivered
					b.mu.Unlock()
					if stalled {
						j.cancel()
					}
				})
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
	if j.idle != nil {
		j.idle.Stop()
	}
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
func (b *Broker) CancelNode(node string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, j := range b.jobs {
		if j.node == node {
			j.cancel()
		}
	}
}
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, j := range b.jobs {
		j.cancel()
	}
}

const PollTimeout = 15 * time.Second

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
