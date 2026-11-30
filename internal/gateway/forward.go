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
	"localaiserver/internal/pool"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

const genericInvalid = "Invalid, unsupported or oversized request; see API documentation"

// dialect carries everything that differs between the OpenAI and Anthropic wire formats.
type dialect struct {
	path      string // upstream path; empty means the node's configured endpoint
	writeErr  func(w http.ResponseWriter, status int, code, msg string)
	reject    func(w http.ResponseWriter, e event.Event, status int, code, msg string)
	normalize func(data []byte, model string, e *event.Event) ([]byte, error)
	// event rewrites one SSE event; terminal marks the last event of a complete stream.
	event     func(name, data, model string, e *event.Event) (outName, out string, terminal bool, err error)
	streamErr string // content-free terminal frame after a truncated stream
}

func (g *Gateway) chatDialect() dialect {
	return dialect{
		writeErr:  apiError,
		reject:    g.reject,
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

// acquire waits in the fair model queue. Requests marked "X-Priority: background"
// only use capacity that no interactive request is waiting for. The fairness key is
// key+user: several users commonly share one tool key and must round-robin among
// themselves instead of one heavy user starving the others.
func (g *Gateway) acquire(r *http.Request, model string, e event.Event, tokens int, affinity string) (*pool.Node, func(bool), error) {
	class := pool.Interactive
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Priority")), "background") {
		class = pool.Background
	}
	return g.pool.AcquireWait(r.Context(), model, pool.Request{
		Key: e.KeyID + "\x00" + e.UserID, Class: class,
		Affinity:     affinity,
		PromptTokens: tokens, // conservative text-only estimate, see analyze
	})
}

// analyze derives, from one decode of the request body, the conversation affinity hash and
// a prompt-token estimate. The hash is hex(sha256(model, key/user, system, tools, first
// non-system message)): system is the Anthropic `system` field plus, for the OpenAI dialect,
// all leading system/developer messages. Hashing the first non-system message keeps users that
// share one system prompt from collapsing onto a single node, while the stable head of a
// growing conversation keeps the hash constant across turns. hash is "" when there is nothing
// to hash.
//
// tokens is a deliberately conservative under-estimate (text content only, ~4 chars/token,
// scaled by 4/5): routing rejects only when it exceeds the context of every node, i.e. when
// the real estimate exceeds 1.25x the context. The engine itself enforces the real limit.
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
		return "", len(body) / 4 * 4 / 5
	}
	chars := textChars(top.System) + textChars(top.Tools)
	for _, m := range raw.Messages {
		chars += textChars(m)
	}
	tokens = chars / 4 * 4 / 5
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
		h.Set(AffinityHeader, affinity) // hash only, never content
	}
	return h
}

// acquireFailure maps a failed AcquireWait to the audited client answer. It is the single
// place for this mapping: busy -> 429, no replica -> 503, anything else (client went away
// while queued) -> 499. The audit event is always written; the client write may fail.
func acquireFailure(err error) (status int, code, msg, retryAfter string) {
	switch {
	case errors.Is(err, pool.ErrQueueFull), errors.Is(err, pool.ErrWaitTimeout):
		return 429, "model_busy", "No model capacity available; retry later", "5"
	case errors.Is(err, pool.ErrContextTooLarge):
		return 400, "context_too_large", "Prompt exceeds the context size of every available server", ""
	case errors.Is(err, pool.ErrUnavailable):
		return 503, "model_unavailable", "Model currently unavailable; retry later", "30"
	}
	return 499, "client_cancelled", "Client cancelled request", ""
}

func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, e event.Event, start time.Time, model string, stream bool, build func(upstreamModel string) []byte, d dialect) {
	body := build(model)
	affinity, tokens := analyze(model, e.KeyID+"\x00"+e.UserID, body)
	n, release, err := g.acquire(r, model, e, tokens, affinity)
	if err != nil {
		status, code, msg, retry := acquireFailure(err)
		if retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		d.reject(w, e, status, code, msg)
		return
	}
	failed := false
	defer func() { release(failed) }()
	e.NodeID = n.Config.ID
	e.Revision = n.Config.Revision
	e.Type = "inference.accepted"
	if err = g.append(e); err != nil {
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
			slog.Error("completion audit write failed; accepted event remains", "request_id", e.RequestID)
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
		failed = ctx.Err() == nil
		e.Outcome = "upstream_unavailable"
		if ctx.Err() != nil {
			e.Status = 504
			e.Outcome = "timeout_or_cancelled"
		}
		d.writeErr(w, e.Status, e.Outcome, "Inference unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		failed = resp.StatusCode >= 500
		e.Outcome = "upstream_rejected"
		d.writeErr(w, 502, e.Outcome, "Inference engine rejected request")
		return
	}
	if stream {
		g.relayStream(w, resp, model, &e, &failed, d)
		if ctx.Err() != nil {
			failed = false
			e.Outcome = "timeout_or_cancelled"
		}
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	if err != nil || len(data) > 16<<20 {
		d.writeErr(w, 502, "invalid_upstream", "Invalid inference response")
		return
	}
	data, err = d.normalize(data, model, &e)
	if err != nil {
		failed = true
		d.writeErr(w, 502, "invalid_upstream", "Invalid inference response")
		return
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
}

func (g *Gateway) relayStream(w http.ResponseWriter, resp *http.Response, model string, e *event.Event, failed *bool, d dialect) {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		*failed = true
		d.writeErr(w, 502, "invalid_upstream", "Expected SSE response")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var name, data strings.Builder
	begun, done := false, false
	flush := func() error {
		if data.Len() == 0 {
			name.Reset()
			return nil
		}
		outName, out, terminal, err := d.event(strings.TrimSuffix(name.String(), "\n"), strings.TrimSuffix(data.String(), "\n"), model, e)
		name.Reset()
		data.Reset()
		if err != nil {
			return err
		}
		done = terminal
		begun = true
		if err := rc.SetWriteDeadline(time.Now().Add(15 * time.Second)); err != nil {
			return err
		}
		if outName != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", outName); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", out); err != nil {
			return err
		}
		return rc.Flush()
	}
	var streamErr error
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if streamErr = flush(); streamErr != nil || done {
				goto finish
			}
		case strings.HasPrefix(line, "event:"):
			name.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "event:")))
			name.WriteByte('\n')
		case strings.HasPrefix(line, "data:"):
			if data.Len()+len(line) > 1<<20 {
				streamErr = errors.New("event too large")
				goto finish
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			data.WriteByte('\n')
		}
	}
	if streamErr == nil {
		streamErr = scanner.Err()
	}
finish:
	if done && streamErr == nil {
		e.Type = "inference.completed"
		e.Status = 200
		e.Outcome = "completed"
		return
	}
	*failed = true
	e.Outcome = "stream_interrupted"
	if !begun {
		d.writeErr(w, 502, "stream_interrupted", "Inference stream interrupted")
		return
	}
	e.Status = 200
	// A truncated stream never completes. The terminal error is content-free.
	_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(w, d.streamErr)
	_ = rc.Flush()
}

// AffinityHeader carries the conversation affinity hash (never content) to the node agent,
// which uses it to keep a conversation on the same engine instance (e.g. the same GPU).
const AffinityHeader = "X-KI-Affinity"
