package gateway

// Forward path shared by /v1/chat/completions and /v1/messages: queue, audit and upstream call.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
	"localaiserver/internal/pool"
	"localaiserver/internal/tunnel"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	genericInvalid = "Ungültige, nicht unterstützte oder zu große Anfrage; siehe API-Dokumentation"

	maxUpstreamBody        = 16 << 20 // largest non-streaming upstream response accepted
	maxSSEEvent            = 1 << 20  // largest single SSE event accepted from upstream
	maxUpstreamErrBody     = 4 << 10  // bytes of an upstream error body inspected, never echoed
	streamWriteDeadline    = 15 * time.Second
	streamErrWriteDeadline = 2 * time.Second
	defaultIdleTimeout     = 60 * time.Second // no upstream bytes for this long aborts a stream

	retryAfterBusy        = "5"
	retryAfterUnavailable = "30"
	retryAfterShutdown    = "10"
	retryAfterLoading     = "10"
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
	// loadOutcome (load path only) gives the audit outcome of an unload once the agent has answered.
	loadOutcome func() string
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
		streamErr: "data: {\"error\":{\"message\":\"Inferenz-Stream unterbrochen\",\"type\":\"gateway_error\",\"code\":" +
			"\"stream_interrupted\"}}\n\n",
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
func fairnessKey(e event.Event) string { return e.KeyID + "\x00" + fairnessUser(e) }

// fairnessUser is the end user inside a key: the client-named sub-user if any, else the key owner.
func fairnessUser(e event.Event) string {
	if e.SubUser != "" {
		return e.SubUser
	}
	return e.UserID
}

// acquire waits in the fair model queue. Requests marked "X-Priority: background" only use
// capacity that no interactive request is waiting for. The wait is also cancelled when the
// gateway begins shutting down, and the request then fails with errShuttingDown. A slot, once
// granted, is not tied to the shutdown signal: in-flight requests may drain.
func (g *Gateway) acquire(
	r *http.Request,
	model string,
	e event.Event,
	tokens int,
	affinity string,
	vision bool,
) (*pool.Node, func(pool.Outcome), error) {
	if g.shutCtx.Err() != nil {
		return nil, nil, errShuttingDown
	}
	arrived := time.Now()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(g.shutCtx, cancel)
	defer stop()
	n, rel, err := g.pool.AcquireWait(ctx, model, pool.Request{
		Key:          e.KeyID,         // fairness level 1: API key (one application)
		User:         fairnessUser(e), // fairness level 2: pseudonymous user within that key
		Class:        priorityClass(r),
		Affinity:     affinity,
		PromptTokens: tokens, // conservative text-only estimate, see analyze
		NeedVision:   vision,
	})
	g.observeQueueWait(model, time.Since(arrived))
	if err != nil && r.Context().Err() == nil && g.shutCtx.Err() != nil && errors.Is(err, context.Canceled) {
		err = errShuttingDown
	}
	return n, rel, err
}

func priorityClass(r *http.Request) pool.Class {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Priority")), "background") {
		return pool.Background
	}
	return pool.Interactive
}

// rerouteLoading takes a free slot on another node for a request whose node still loads, as fair as a queued request:
// it never jumps the queue. On success it closes the first answer and audits the move.
func (g *Gateway) rerouteLoading(r *http.Request, e event.Event, model, affinity string, tokens int, vision bool,
	from *pool.Node, resp *http.Response) (*pool.Node, func(pool.Outcome)) {
	req := pool.Request{Key: e.KeyID, User: fairnessUser(e), Class: priorityClass(r), Affinity: affinity,
		PromptTokens: tokens, NeedVision: vision}
	n, rel := g.pool.AcquireOther(model, req, from)
	if n != nil {
		reason := loadingCode(peekBody(resp))
		resp.Body.Close()
		g.auditReroute(e, n.Config.ID, reason)
	}
	return n, rel
}

// auditReroute records that a request moved away from the node in e.NodeID to node to; the outcome names the reason.
func (g *Gateway) auditReroute(e event.Event, to, reason string) {
	from := e.NodeID
	e.Type, e.NodeID, e.Outcome, e.Status = "inference.rerouted", to, reason+" from "+from, 200
	_ = g.append(e)
}

// estimateTokens turns a count of text characters into a deliberately low token estimate:
// roughly 4 characters per token, scaled by 4/5. Real tokenizers produce more tokens for
// code and JSON than that ratio suggests, and routing rejects a request only when this
// estimate exceeds the context of every node, so under-estimating avoids false rejections
// (the engine enforces the real limit). Equivalent to rejecting only above ~1.25x the context.
func estimateTokens(chars int) int { return chars / 4 * 4 / 5 }

// analyze returns the conversation affinity hash (hex sha256 of model, who, system, tools and
// the first non-system message) and a prompt-token estimate; who is the fairnessKey.
// The first message keeps the hash stable across turns while users sharing a system prompt
// do not collapse onto one node. hash is "" when the body cannot be analyzed.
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
		return 429, "model_busy", "Keine Modellkapazität frei; später erneut versuchen", retryAfterBusy
	case errors.Is(err, pool.ErrContextTooLarge):
		return 400, "context_too_large", "Der Prompt überschreitet die Kontextgröße aller verfügbaren Server", ""
	case errors.Is(err, pool.ErrNoVision):
		return 400, "model_has_no_vision", noVisionMsg, ""
	case errors.Is(err, pool.ErrUnavailable):
		return 503, "model_unavailable", "Modell derzeit nicht verfügbar; später erneut versuchen", retryAfterUnavailable
	case errors.Is(err, errShuttingDown):
		return 503, "shutting_down", "Gateway wird beendet; später erneut versuchen", retryAfterShutdown
	case errors.Is(err, pool.ErrKeyRevoked):
		return 401, "key_revoked", "API-Schlüssel wurde widerrufen", ""
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return 499, "client_cancelled", "Anfrage vom Client abgebrochen", ""
	}
	return 503, "internal_error", "Interner Fehler; später erneut versuchen", retryAfterUnavailable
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

// noteUse records the use of the model for the unload rule and audits an unload request; the returned func (to be
// deferred) writes the audit once the agent has answered.
func (g *Gateway) noteUse(r *http.Request, e event.Event, model string, d dialect) func() {
	unload := unloadRequested(r.Header.Get(management.KeepAliveHeader))
	if !unload || d.path != management.LoadPath { // an unload request is no use of the model
		g.usage.note(model, ownerOf(e), g.now())
	}
	switch {
	case unload && d.loadOutcome != nil:
		return func() { g.auditUnload(e, d.loadOutcome()) } // the agent decides: it ignores it while a keep-alive runs
	case unload:
		g.auditUnload(e, "forwarded")
	}
	return func() {}
}

func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, e event.Event, start time.Time, model string, stream, vision bool,
	build func(upstreamModel string) []byte, d dialect) {
	body := build(model)
	affinity, tokens := analyze(model, fairnessKey(e), body)
	n, release, err := g.acquire(r, model, e, tokens, affinity, vision)
	if err != nil {
		g.rejectAcquire(w, e, d, err)
		return
	}
	fault := faultNone
	defer func() { release(fault.outcome()) }()
	e.NodeID = n.Config.ID
	e.Revision = n.Config.Revision
	g.annotatePin(r.Context(), &e, n.Config.Model)
	defer g.noteUse(r, e, model, d)()
	e.Type = "inference.accepted"
	if err = g.append(e); err != nil {
		slog.Error("accepted audit write failed", "request_id", e.RequestID, "err", err)
		d.writeErr(w, 503, "audit_unavailable", "Audit-Speicher nicht verfügbar")
		return
	}
	e.Type = "inference.failed"
	e.Status = 502
	e.Outcome = "upstream_failure"
	sent := time.Now()
	defer func() { g.auditTerminal(e, n.Config.ID, sent, start) }()
	ctx, cancel := context.WithTimeout(r.Context(), g.cfg.Timeout())
	defer cancel()
	up := upstreamCall{n: n, model: model, affinity: affinity, keepAlive: r.Header.Get(management.KeepAliveHeader),
		body: body, build: build, d: d}
	resp, f, ok := g.sendUpstream(ctx, w, up, &e)
	if !ok {
		fault = f
		return
	}
	if n.Agent() && resp.StatusCode == 503 && loadingCode(peekBody(resp)) != "" {
		// Nothing was written to the client yet: try one other node before passing the 503 on.
		if n2, rel2 := g.rerouteLoading(r, e, model, affinity, tokens, vision, n, resp); n2 != nil {
			release(pool.OutcomeNeutral) // loading is no fault of the first node
			n, release = n2, rel2
			e.NodeID, e.Revision = n.Config.ID, n.Config.Revision
			up.n = n
			if resp, f, ok = g.sendUpstream(ctx, w, up, &e); !ok {
				fault = f
				return
			}
		}
	}
	defer func() { resp.Body.Close() }()
	fault = g.handleResponse(ctx, cancel, w, resp, stream, model, &e, d)
}

// peekBody returns the start of an upstream error body and leaves resp.Body readable from the beginning.
func peekBody(resp *http.Response) []byte {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBody))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(b), resp.Body), resp.Body}
	return b
}

// auditTerminal writes the terminal audit event and feeds the node's speed estimate.
func (g *Gateway) auditTerminal(e event.Event, nodeID string, sent, start time.Time) {
	if e.Type == "inference.completed" && e.CompletionTokens != nil {
		// elapsed includes prompt processing; a rough but monotone speed signal.
		g.pool.Observe(nodeID, int(*e.CompletionTokens), time.Since(sent))
	}
	e.DurationMS = time.Since(start).Milliseconds()
	if err := g.append(e); err != nil {
		slog.Error("completion audit write failed; accepted event remains", "request_id", e.RequestID, "err", err)
	}
}

func (g *Gateway) rejectAcquire(w http.ResponseWriter, e event.Event, d dialect, err error) {
	status, code, msg, retry := acquireFailure(err)
	if code == "internal_error" {
		slog.Error("queue acquire failed", "request_id", e.RequestID, "err", err)
	}
	if retry != "" {
		w.Header().Set("Retry-After", retry)
	}
	g.rejectWith(d.writeErr, w, e, status, code, msg)
}

// upstreamCall bundles what one upstream request needs.
type upstreamCall struct {
	n        *pool.Node
	model    string
	affinity string
	// keepAlive is the validated keep-alive seconds for our own agents, "" = none.
	keepAlive string
	body      []byte
	build     func(upstreamModel string) []byte
	d         dialect
}

// sendUpstream performs the request. On failure it answers the client, fills e and returns
// the node fault with ok false.
func (g *Gateway) sendUpstream(
	ctx context.Context,
	w http.ResponseWriter,
	up upstreamCall,
	e *event.Event,
) (*http.Response, faultKind, bool) {
	n, d := up.n, up.d
	url := n.Endpoint()
	if d.path != "" {
		url = n.EndpointPath(d.path)
	}
	if d.path == management.LoadPath && !n.Agent() {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, faultNone, true
	}
	upBody := up.body
	if n.Config.UpstreamModel != up.model {
		upBody = up.build(n.Config.UpstreamModel)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(upBody))
	if err != nil {
		d.writeErr(w, 500, "internal_error", "Upstream-Anfrage konnte nicht erstellt werden")
		return nil, faultNone, false
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range upstreamHeaders(n, up.affinity) {
		req.Header[k] = v
	}
	if up.keepAlive != "" && n.Agent() {
		req.Header.Set(management.KeepAliveHeader, up.keepAlive)
	}
	// the agent must not wait for a load longer than the gateway does; 0 would mean "unknown", so send at least 1
	if dl, ok := ctx.Deadline(); ok && n.Agent() {
		req.Header.Set(management.LoadDeadlineHeader, strconv.Itoa(loadDeadlineSeconds(dl)))
	}
	if n.Config.KeyEnv != "" {
		req.Header.Set("Authorization", "Bearer "+os.Getenv(n.Config.KeyEnv))
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		return nil, g.failSend(ctx, w, err, e, d), false
	}
	return resp, faultNone, true
}

// loadDeadlineSeconds is the time left until dl in whole seconds, at least 1: 0 would mean "unknown" to the agent,
// which then waits the full load time.
func loadDeadlineSeconds(dl time.Time) int { return max(1, int(time.Until(dl).Seconds())) }

// failSend classifies a transport error, answers the client and returns the node fault.
func (g *Gateway) failSend(ctx context.Context, w http.ResponseWriter, err error, e *event.Event, d dialect) faultKind {
	fault := faultNone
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
		d.writeErr(w, 429, "model_busy", "Keine Modellkapazität frei; später erneut versuchen")
		return faultNone
	default:
		fault = faultTransport
	}
	d.writeErr(w, e.Status, e.Outcome, "Inferenz nicht verfügbar")
	return fault
}

// handleResponse relays or reads the upstream answer and returns the node fault.
func (g *Gateway) handleResponse(
	ctx context.Context,
	cancel context.CancelFunc,
	w http.ResponseWriter,
	resp *http.Response,
	stream bool,
	model string,
	e *event.Event,
	d dialect,
) faultKind {
	if resp.StatusCode != 200 {
		return g.rejectUpstream(w, resp, e, d)
	}
	if stream {
		return g.relayStream(ctx, cancel, w, resp, model, e, d)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBody+1))
	if err != nil || len(data) > maxUpstreamBody {
		d.writeErr(w, 502, "invalid_upstream", "Ungültige Antwort der Inferenz")
		if err != nil && ctx.Err() == nil {
			return faultTransport
		}
		if err == nil {
			return faultServer
		}
		return faultNone
	}
	data, err = d.normalize(data, model, e)
	if err != nil {
		d.writeErr(w, 502, "invalid_upstream", "Ungültige Antwort der Inferenz")
		return faultServer
	}
	e.Type = "inference.completed"
	e.Outcome = "completed"
	e.Status = 200
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	if _, err = w.Write(data); err != nil {
		e.Type = "inference.failed"
		e.Outcome = "client_disconnected"
	}
	return faultOK
}

// loadingCode returns the code of an agent's "model not up yet" answer, or "" for any other body.
func loadingCode(body []byte) string {
	var v struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &v) == nil && (v.Error == management.ErrModelLoading || v.Error == management.ErrInsufficientMemorySlot) {
		return v.Error
	}
	return ""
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
			// the English prefix stays: Claude Code matches "prompt is too long" to compact
			d.writeErr(w, 400, "context_too_large", "Prompt is too long: er überschreitet das Kontextfenster der Inferenz-Engine")
		} else {
			e.Outcome = "upstream_invalid_request"
			d.writeErr(w, 400, "invalid_request", genericInvalid)
		}
		return faultNone
	}
	if resp.StatusCode == 503 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBody))
		if code := loadingCode(b); code != "" {
			// An on-demand model that is still loading is no fault of the node.
			e.Status, e.Outcome = 503, code
			w.Header().Set("Retry-After", retryAfterLoading)
			d.writeErr(w, 503, code, "Das Modell wird geladen; später erneut versuchen")
			return faultNone
		}
	}
	e.Outcome = "upstream_rejected"
	d.writeErr(w, 502, e.Outcome, "Die Inferenz-Engine hat die Anfrage abgelehnt")
	if resp.StatusCode >= 500 {
		return faultServer
	}
	return faultNone
}
