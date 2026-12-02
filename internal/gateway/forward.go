package gateway

// Shared forward path of /v1/chat/completions and /v1/messages: queue, audit
// accepted -> terminal, upstream request, non-stream read and SSE relay.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
	"localaiserver/internal/pool"
	"localaiserver/internal/tunnel"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

const (
	genericInvalid = "Invalid, unsupported or oversized request; see API documentation"

	maxUpstreamBody        = 16 << 20 // largest non-streaming upstream response accepted
	maxSSEEvent            = 1 << 20  // largest single SSE event accepted from upstream
	maxUpstreamErrBody     = 4 << 10  // bytes of an upstream error body inspected, never echoed
	streamWriteDeadline    = 15 * time.Second
	streamErrWriteDeadline = 2 * time.Second
	defaultIdleTimeout     = 60 * time.Second // no upstream bytes for this long aborts a stream

	retryAfterBusy        = "5"
	retryAfterUnavailable = "30"
	retryAfterShutdown    = "10"
)

var (
	errShuttingDown    = errors.New("gateway shutting down")
	errInvalidUpstream = errors.New("invalid upstream stream")
	sseNameRE          = regexp.MustCompile(`^[a-z_]{1,64}$`)
)

// dialect carries everything that differs between the OpenAI and Anthropic wire formats.
type dialect struct {
	path      string // upstream path; empty means the node's configured endpoint
	writeErr  func(w http.ResponseWriter, status int, code, msg string)
	normalize func(data []byte, model string, e *event.Event) ([]byte, error)
	// event rewrites one SSE event; name is the validated upstream event name or "";
	// terminal marks the last event of a complete stream.
	event     func(name, data, model string, e *event.Event) (outName, out string, terminal bool, err error)
	streamErr string // content-free terminal frame after a truncated stream
}

func (g *Gateway) chatDialect() dialect {
	return dialect{
		writeErr:  apiError,
		normalize: normalize,
		event: func(_, data, model string, e *event.Event) (string, string, bool, error) {
			if data == "[DONE]" {
				return "", data, true, nil
			}
			out, err := normalize([]byte(data), model, e)
			return "", string(out), false, err
		},
		streamErr: "data: {\"error\":{\"message\":\"Inference stream interrupted\",\"type\":\"gateway_error\",\"code\":\"stream_interrupted\"}}\n\n",
	}
}

// faultKind classifies an upstream outcome; the pool alone decides what it means for the node
// (see pool.Outcome for the health policy; the gateway keeps no streak of its own).
type faultKind int

const (
	faultNone      faultKind = iota // neutral: client problems, 4xx, cancellations, local capacity/validation errors
	faultOK                         // the node answered correctly
	faultTransport                  // connection error, timeout or idle stall
	faultServer                     // upstream 5xx or invalid content
)

// outcome maps a fault to the pool's tri-state release.
func (k faultKind) outcome() pool.Outcome {
	switch k {
	case faultOK:
		return pool.OutcomeOK
	case faultTransport, faultServer:
		return pool.OutcomeFailure
	}
	return pool.OutcomeNeutral
}

// isCapacityError reports a local tunnel capacity refusal (all job slots for an outbound
// agent are in use). It says nothing about the node's health, so it is neutral.
func isCapacityError(err error) bool { return errors.Is(err, tunnel.ErrCapacity) }

// fairnessKey only feeds the conversation-affinity hash (key+user, so users sharing one tool
// key keep separate affinity). Queue fairness itself uses the event's Key and User.
func fairnessKey(e event.Event) string { return e.KeyID + "\x00" + e.UserID }

// acquire waits in the fair model queue. Requests marked "X-Priority: background" only use
// capacity that no interactive request is waiting for. The wait is also cancelled when the
// gateway begins shutting down, and the request then fails with errShuttingDown. A slot, once
// granted, is not tied to the shutdown signal: in-flight requests may drain.
func (g *Gateway) acquire(r *http.Request, model string, e event.Event, tokens int, affinity string) (*pool.Node, func(pool.Outcome), error) {
	if g.shutCtx.Err() != nil {
		return nil, nil, errShuttingDown
	}
	class := pool.Interactive
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Priority")), "background") {
		class = pool.Background
	}
	arrived := time.Now()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(g.shutCtx, cancel)
	defer stop()
	n, rel, err := g.pool.AcquireWait(ctx, model, pool.Request{
		Key:          e.KeyID,  // fairness level 1: API key (one application)
		User:         e.UserID, // fairness level 2: pseudonymous user within that key
		Class:        class,
		Affinity:     affinity,
		PromptTokens: tokens, // conservative text-only estimate, see analyze
	})
	g.observeQueueWait(model, time.Since(arrived))
	if err != nil && r.Context().Err() == nil && g.shutCtx.Err() != nil && errors.Is(err, context.Canceled) {
		err = errShuttingDown
	}
	return n, rel, err
}

// estimateTokens turns a count of text characters into a deliberately low token estimate:
// roughly 4 characters per token, scaled by 4/5. Real tokenizers produce more tokens for
// code and JSON than that ratio suggests, and routing rejects a request only when this
// estimate exceeds the context of every node, so under-estimating avoids false rejections
// (the engine enforces the real limit). Equivalent to rejecting only above ~1.25x the context.
func estimateTokens(chars int) int { return chars / 4 * 4 / 5 }

// analyze derives, from one decode of the request body, the conversation affinity hash and
// a prompt-token estimate. who is the fairnessKey. The hash is hex(sha256(model, who, system,
// tools, first non-system message)): system is the Anthropic `system` field plus, for the
// OpenAI dialect, all leading system/developer messages. Hashing the first non-system message
// keeps users that share one system prompt from collapsing onto a single node, while the
// stable head of a growing conversation keeps the hash constant across turns. hash is "" when
// the body cannot be analyzed or there is nothing to hash. tokens comes from estimateTokens
// over the text content of system, tools and messages (the whole body size when the body
// cannot be analyzed).
func analyze(model, who string, body []byte) (hash string, tokens int) {
	var top struct {
		System   json.RawMessage `json:"system"`
		Tools    json.RawMessage `json:"tools"`
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	var raw struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(body, &top) != nil || json.Unmarshal(body, &raw) != nil || len(raw.Messages) != len(top.Messages) {
		return "", estimateTokens(len(body))
	}
	chars := textChars(top.System) + textChars(top.Tools)
	for _, m := range raw.Messages {
		chars += textChars(m)
	}
	tokens = estimateTokens(chars)
	if len(top.System) == 0 && len(top.Tools) == 0 && len(raw.Messages) == 0 {
		return "", tokens
	}
	h := sha256.New()
	h.Write([]byte(model + "\x00" + who + "\x00"))
	h.Write(top.System)
	i := 0
	for ; i < len(top.Messages) && (top.Messages[i].Role == "system" || top.Messages[i].Role == "developer"); i++ {
		h.Write([]byte{1})
		h.Write(raw.Messages[i])
	}
	h.Write([]byte{0})
	h.Write(top.Tools)
	h.Write([]byte{0})
	if i < len(raw.Messages) {
		h.Write(raw.Messages[i])
	}
	return hex.EncodeToString(h.Sum(nil)), tokens
}

// textChars counts the characters of all JSON string values (not keys, not syntax); binary
// payloads under "data"/"url" (inline images) are skipped.
func textChars(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0
	}
	var walk func(v any) int
	walk = func(v any) int {
		switch x := v.(type) {
		case string:
			return len(x)
		case []any:
			n := 0
			for _, e := range x {
				n += walk(e)
			}
			return n
		case map[string]any:
			n := 0
			for k, e := range x {
				if k == "data" || k == "url" {
					continue
				}
				n += walk(e)
			}
			return n
		}
		return 0
	}
	return walk(v)
}

// upstreamHeaders returns the extra request headers for node n. The affinity hash is a stable
// pseudonymous id and is only sent to our own node agents, never to static/external engines.
func upstreamHeaders(n *pool.Node, affinity string) http.Header {
	h := http.Header{}
	if affinity != "" && n.Agent() {
		h.Set(management.AffinityHeader, affinity) // hash only, never content
	}
	return h
}

// acquireFailure maps a failed AcquireWait to the audited client answer. It is the single
// place for this mapping: busy -> 429, no replica -> 503, shutdown -> 503, client gone or
// deadline -> 499, anything unknown -> 503 internal_error. The audit event is always
// written; the client write may fail.
func acquireFailure(err error) (status int, code, msg, retryAfter string) {
	switch {
	case errors.Is(err, pool.ErrQueueFull), errors.Is(err, pool.ErrWaitTimeout):
		return 429, "model_busy", "No model capacity available; retry later", retryAfterBusy
	case errors.Is(err, pool.ErrContextTooLarge):
		return 400, "context_too_large", "Prompt exceeds the context size of every available server", ""
	case errors.Is(err, pool.ErrUnavailable):
		return 503, "model_unavailable", "Model currently unavailable; retry later", retryAfterUnavailable
	case errors.Is(err, errShuttingDown):
		return 503, "shutting_down", "Gateway is shutting down; retry later", retryAfterShutdown
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return 499, "client_cancelled", "Client cancelled request", ""
	}
	return 503, "internal_error", "Internal error; retry later", retryAfterUnavailable
}

// contextOverflow reports whether an upstream 400/413 body says the prompt did not fit the
// context window. Only a bounded prefix is inspected and nothing of it is ever returned.
func contextOverflow(body []byte) bool {
	s := strings.ToLower(string(body))
	for _, k := range []string{"exceeds the available context", "context size", "too long"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, e event.Event, start time.Time, model string, stream bool, build func(upstreamModel string) []byte, d dialect) {
	body := build(model)
	who := fairnessKey(e)
	affinity, tokens := analyze(model, who, body)
	n, release, err := g.acquire(r, model, e, tokens, affinity)
	if err != nil {
		status, code, msg, retry := acquireFailure(err)
		if code == "internal_error" {
			slog.Error("queue acquire failed", "request_id", e.RequestID, "err", err)
		}
		if retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		g.rejectWith(d.writeErr, w, e, status, code, msg)
		return
	}
	fault := faultNone
	defer func() { release(fault.outcome()) }()
	e.NodeID = n.Config.ID
	e.Revision = n.Config.Revision
	e.Type = "inference.accepted"
	if err = g.append(e); err != nil {
		slog.Error("accepted audit write failed", "request_id", e.RequestID, "err", err)
		d.writeErr(w, 503, "audit_unavailable", "Audit storage unavailable")
		return
	}
	e.Type = "inference.failed"
	e.Status = 502
	e.Outcome = "upstream_failure"
	sent := time.Now()
	defer func() {
		if e.Type == "inference.completed" && e.CompletionTokens != nil {
			// elapsed includes prompt processing; a rough but monotone speed signal.
			g.pool.Observe(n.Config.ID, int(*e.CompletionTokens), time.Since(sent))
		}
		e.DurationMS = time.Since(start).Milliseconds()
		if err := g.append(e); err != nil {
			slog.Error("completion audit write failed; accepted event remains", "request_id", e.RequestID, "err", err)
		}
	}()
	ctx, cancel := context.WithTimeout(r.Context(), g.cfg.Timeout())
	defer cancel()
	url := n.Endpoint()
	if d.path != "" {
		url = n.EndpointPath(d.path)
	}
	upBody := body
	if n.Config.UpstreamModel != model {
		upBody = build(n.Config.UpstreamModel)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(upBody))
	if err != nil {
		d.writeErr(w, 500, "internal_error", "Cannot construct upstream request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range upstreamHeaders(n, affinity) {
		req.Header[k] = v
	}
	if n.Config.KeyEnv != "" {
		req.Header.Set("Authorization", "Bearer "+os.Getenv(n.Config.KeyEnv))
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		e.Outcome = "upstream_unavailable"
		switch {
		case ctx.Err() != nil:
			e.Status = 504
			e.Outcome = "timeout_or_cancelled"
		case errors.Is(err, tunnel.ErrRequestTooLarge):
			e.Status, e.Outcome = 413, "request_too_large" // client-side: neutral for the node
		case errors.Is(err, tunnel.ErrInvalidRequest):
			e.Status, e.Outcome = 400, "invalid_request"
		case isCapacityError(err):
			e.Status, e.Outcome = 429, "tunnel_capacity" // local saturation: neutral for the node
			w.Header().Set("Retry-After", retryAfterBusy)
			d.writeErr(w, 429, "model_busy", "No model capacity available; retry later")
			return
		default:
			fault = faultTransport
		}
		d.writeErr(w, e.Status, e.Outcome, "Inference unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		fault = g.rejectUpstream(w, resp, &e, d)
		return
	}
	if stream {
		fault = g.relayStream(ctx, cancel, w, resp, model, &e, d)
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBody+1))
	if err != nil || len(data) > maxUpstreamBody {
		if err != nil && ctx.Err() == nil {
			fault = faultTransport
		} else if err == nil {
			fault = faultServer
		}
		d.writeErr(w, 502, "invalid_upstream", "Invalid inference response")
		return
	}
	data, err = d.normalize(data, model, &e)
	if err != nil {
		fault = faultServer
		d.writeErr(w, 502, "invalid_upstream", "Invalid inference response")
		return
	}
	fault = faultOK
	e.Type = "inference.completed"
	e.Outcome = "completed"
	e.Status = 200
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	if _, err = w.Write(data); err != nil {
		e.Type = "inference.failed"
		e.Outcome = "client_disconnected"
	}
}

// rejectUpstream answers a non-200 upstream status. 400/413 mean the request itself was
// refused (typically the prompt exceeds the context): the client gets a 400 so tools can
// react (compact the conversation) and the node is not blamed. Other 4xx stay a generic 502
// and are neutral; 5xx count towards the node's failure streak. Upstream text is never echoed.
func (g *Gateway) rejectUpstream(w http.ResponseWriter, resp *http.Response, e *event.Event, d dialect) faultKind {
	if resp.StatusCode == 400 || resp.StatusCode == 413 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBody))
		e.Status = 400
		if contextOverflow(b) {
			e.Outcome = "upstream_context_too_large"
			d.writeErr(w, 400, "context_too_large", "Prompt is too long: it exceeds the context window of the inference engine")
		} else {
			e.Outcome = "upstream_invalid_request"
			d.writeErr(w, 400, "invalid_request", genericInvalid)
		}
		return faultNone
	}
	e.Outcome = "upstream_rejected"
	d.writeErr(w, 502, e.Outcome, "Inference engine rejected request")
	if resp.StatusCode >= 500 {
		return faultServer
	}
	return faultNone
}

// clientError marks a failure to write to the client; it never counts against the node.
type clientError struct{ error }

func (c clientError) Unwrap() error { return c.error }

// idleWatch cancels a stream when upstream sends no bytes for d.
type idleWatch struct {
	t     *time.Timer
	d     time.Duration
	fired atomic.Bool
}

func newIdleWatch(d time.Duration, cancel context.CancelFunc) *idleWatch {
	w := &idleWatch{d: d}
	w.t = time.AfterFunc(d, func() {
		w.fired.Store(true)
		cancel()
	})
	return w
}

type idleReader struct {
	r io.Reader
	w *idleWatch
}

func (i idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.w.t.Reset(i.w.d)
	}
	return n, err
}

// relayStream copies an upstream SSE stream to the client event by event and fills in the
// audit event. The result tells the caller how to treat the node.
func (g *Gateway) relayStream(ctx context.Context, cancel context.CancelFunc, w http.ResponseWriter, resp *http.Response, model string, e *event.Event, d dialect) faultKind {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		d.writeErr(w, 502, "invalid_upstream", "Expected SSE response")
		return faultServer
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	// llama-server streams tokens continuously, so 60 s without any byte is a real stall, not
	// a slow model. It counts as one failure per stalled stream (one release per request).
	idle := newIdleWatch(g.idleTimeout, cancel)
	defer idle.t.Stop()
	scanner := bufio.NewScanner(idleReader{resp.Body, idle})
	scanner.Buffer(make([]byte, 4096), maxSSEEvent)
	var name string
	var data strings.Builder
	begun, done := false, false
	flush := func() error {
		evName := name
		name = ""
		if data.Len() == 0 {
			return nil
		}
		if !sseNameRE.MatchString(evName) {
			evName = ""
		}
		outName, out, terminal, err := d.event(evName, strings.TrimSuffix(data.String(), "\n"), model, e)
		data.Reset()
		if err != nil {
			return errInvalidUpstream
		}
		done = terminal
		begun = true
		if err := rc.SetWriteDeadline(time.Now().Add(streamWriteDeadline)); err != nil {
			return clientError{err}
		}
		if outName != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", outName); err != nil {
				return clientError{err}
			}
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", out); err != nil {
			return clientError{err}
		}
		if err := rc.Flush(); err != nil {
			return clientError{err}
		}
		return nil
	}
	pump := func() error {
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if err := flush(); err != nil || done {
					return err
				}
			case strings.HasPrefix(line, "event:"):
				name = strings.TrimSpace(strings.TrimPrefix(line, "event:")) // only the last one counts
			case strings.HasPrefix(line, "data:"):
				if data.Len()+len(line) > maxSSEEvent {
					return errInvalidUpstream
				}
				data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
				data.WriteByte('\n')
			}
		}
		return scanner.Err()
	}
	err := pump()
	var clientErr clientError
	fault := faultTransport
	switch {
	case done && err == nil:
		e.Type = "inference.completed"
		e.Status = 200
		e.Outcome = "completed"
		return faultOK
	case idle.fired.Load():
		e.Outcome = "upstream_idle_timeout"
		e.Status = 504
	case errors.As(err, &clientErr):
		e.Outcome = "client_disconnected"
		e.Status = 200
		return faultNone
	case ctx.Err() != nil:
		e.Outcome = "timeout_or_cancelled"
		fault = faultNone
	case errors.Is(err, errInvalidUpstream), errors.Is(err, bufio.ErrTooLong):
		e.Outcome = "stream_interrupted"
		fault = faultServer
	default:
		e.Outcome = "stream_interrupted"
	}
	if !begun {
		d.writeErr(w, 502, "stream_interrupted", "Inference stream interrupted")
		return fault
	}
	e.Status = 200
	// A truncated stream never completes. The terminal error is content-free.
	_ = rc.SetWriteDeadline(time.Now().Add(streamErrWriteDeadline))
	_, _ = io.WriteString(w, d.streamErr)
	_ = rc.Flush()
	return fault
}
