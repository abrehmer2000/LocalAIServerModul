package gateway

// Anthropic Messages API (POST /v1/messages) so that tools such as Claude Code
// can use the gateway. POST /v1/messages/count_tokens is intentionally not
// implemented and answers 404 in Anthropic error shape.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

var anthropicFields = map[string]bool{"model": true, "messages": true, "system": true, "max_tokens": true, "tools": true,
	"tool_choice": true, "stream": true, "temperature": true, "top_p": true, "stop_sequences": true, "metadata": true}

// anthropicDropped lists fields that clients such as Claude Code send routinely but that a
// local engine cannot honour (hosted-only features). They are accepted and removed so the
// request does not fail; everything else unknown is still rejected.
var anthropicDropped = []string{"metadata", "thinking", "context_management", "service_tier", "top_k"}

func anthropicErrType(status int) string {
	switch status {
	case 400, 415, 422:
		return "invalid_request_error"
	case 401:
		return "authentication_error"
	case 403:
		return "permission_error"
	case 404:
		return "not_found_error"
	case 413:
		return "request_too_large"
	case 429:
		return "rate_limit_error"
	case 503, 529:
		return "overloaded_error"
	}
	return "api_error"
}
func anthropicError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"type": "error", "error": map[string]any{"type": anthropicErrType(status), "message": msg}})
}

// anthropicWriter converts the OpenAI-shaped errors written by identify().
type anthropicWriter struct {
	http.ResponseWriter
	status int
}

func (a *anthropicWriter) WriteHeader(s int) { a.status = s; a.ResponseWriter.WriteHeader(s) }
func (a *anthropicWriter) Write(b []byte) (int, error) {
	if a.status < 400 {
		return a.ResponseWriter.Write(b)
	}
	var v struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &v)
	out, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": anthropicErrType(a.status), "message": v.Error.Message}})
	_, err := a.ResponseWriter.Write(append(out, '\n'))
	return len(b), err
}

func (g *Gateway) rejectA(w http.ResponseWriter, e event.Event, status int, code, msg string) {
	e.Type = "request.rejected"
	e.Status = status
	e.Outcome = code
	if err := g.append(e); err != nil {
		slog.Error("audit write failed", "request_id", e.RequestID)
		anthropicError(w, 503, "Audit storage unavailable")
		return
	}
	anthropicError(w, status, msg)
}

func (g *Gateway) countTokens(w http.ResponseWriter, r *http.Request) {
	e, ok := g.identify(&anthropicWriter{ResponseWriter: w, status: 200}, r)
	if !ok {
		return
	}
	g.rejectA(w, e, 404, "not_supported", "count_tokens is not supported by this gateway")
}

func validAnthropicContent(raw json.RawMessage, allowed map[string]bool) error {
	t := bytes.TrimSpace(raw)
	if len(t) > 0 && t[0] == '"' {
		return nil
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(t, &blocks) != nil || len(blocks) == 0 {
		return errors.New("content must be string or non-empty block array")
	}
	for _, b := range blocks {
		var typ string
		if json.Unmarshal(b["type"], &typ) != nil || !allowed[typ] {
			return errors.New("unsupported content block type (only text, tool_use, tool_result)")
		}
	}
	return nil
}

type anthropicReq struct {
	model  string
	stream bool
	fields map[string]json.RawMessage
}

func decodeAnthropic(w http.ResponseWriter, r *http.Request, c config.Config) (anthropicReq, error) {
	var q anthropicReq
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, c.MaxBodyBytes))
	if err := d.Decode(&q.fields); err != nil || q.fields == nil {
		if err == nil {
			err = errors.New("object required")
		}
		return q, err
	}
	if d.Decode(new(any)) != io.EOF {
		return q, errors.New("trailing JSON")
	}
	for k := range q.fields {
		if !anthropicFields[k] && !slices.Contains(anthropicDropped, k) {
			return q, errors.New("unknown field " + k)
		}
	}
	for _, k := range anthropicDropped { // metadata may carry user identifiers: never forward
		delete(q.fields, k)
	}
	if json.Unmarshal(q.fields["model"], &q.model) != nil || !config.ValidID(q.model) {
		return q, errors.New("invalid model")
	}
	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(q.fields["messages"], &msgs) != nil || len(msgs) == 0 || len(msgs) > 1024 {
		return q, errors.New("1-1024 messages required")
	}
	for _, m := range msgs {
		if m.Role != "user" && m.Role != "assistant" {
			return q, errors.New("role must be user or assistant")
		}
		if err := validAnthropicContent(m.Content, map[string]bool{"text": true, "tool_use": true, "tool_result": true}); err != nil {
			return q, err
		}
	}
	if raw, ok := q.fields["system"]; ok {
		if err := validAnthropicContent(raw, map[string]bool{"text": true}); err != nil {
			return q, err
		}
	}
	var mt int
	if json.Unmarshal(q.fields["max_tokens"], &mt) != nil || mt < 1 || mt > c.MaxOutputTokens {
		return q, errors.New("max_tokens required and within configured range")
	}
	if raw, ok := q.fields["stream"]; ok && json.Unmarshal(raw, &q.stream) != nil {
		return q, errors.New("invalid stream")
	}
	for _, f := range []struct {
		k  string
		hi float64
	}{{"temperature", 1}, {"top_p", 1}} {
		if raw, ok := q.fields[f.k]; ok {
			var x float64
			if json.Unmarshal(raw, &x) != nil || x < 0 || x > f.hi {
				return q, errors.New(f.k + " out of range")
			}
		}
	}
	if raw, ok := q.fields["stop_sequences"]; ok {
		var s []string
		if json.Unmarshal(raw, &s) != nil || len(s) > 4 {
			return q, errors.New("invalid stop_sequences")
		}
	}
	if raw, ok := q.fields["tools"]; ok {
		var tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"input_schema"`
			Type        string          `json:"type"`
		}
		if json.Unmarshal(raw, &tools) != nil || len(tools) > 128 {
			return q, errors.New("invalid tools")
		}
		for _, t := range tools {
			if !toolNameRE.MatchString(t.Name) || (t.Type != "" && t.Type != "custom") || !isJSONObject(t.InputSchema) {
				return q, errors.New("invalid tool definition")
			}
		}
	}
	if raw, ok := q.fields["tool_choice"]; ok {
		var tc struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &tc) != nil || (tc.Type != "auto" && tc.Type != "any" && tc.Type != "none" && tc.Type != "tool") ||
			(tc.Type == "tool" && !toolNameRE.MatchString(tc.Name)) {
			return q, errors.New("invalid tool_choice")
		}
	}
	return q, nil
}

func (g *Gateway) messages(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	e, ok := g.identify(&anthropicWriter{ResponseWriter: w, status: 200}, r)
	if !ok {
		return
	}
	if ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]; ct != "application/json" {
		g.rejectA(w, e, 415, "invalid_content_type", "Content-Type application/json required")
		return
	}
	q, err := decodeAnthropic(w, r, g.cfg)
	if err != nil {
		status := 400
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = 413
		}
		g.rejectA(w, e, status, "invalid_request", "Invalid, unsupported or oversized request: "+err.Error())
		return
	}
	e.Model = q.model
	if !g.pool.Has(q.model) {
		g.rejectA(w, e, 404, "model_not_found", "Unknown model")
		return
	}
	n, release, err := g.acquire(r, q.model, e.KeyID)
	if err != nil {
		if busy(err) {
			w.Header().Set("Retry-After", "5")
			g.rejectA(w, e, 429, "model_busy", "No model capacity available; retry later")
		}
		return
	}
	failed := false
	defer func() { release(failed) }()
	e.NodeID = n.Config.ID
	e.Revision = n.Config.Revision
	e.Type = "inference.accepted"
	if err = g.append(e); err != nil {
		anthropicError(w, 503, "Audit storage unavailable")
		return
	}
	e.Type = "inference.failed"
	e.Status = 502
	e.Outcome = "upstream_failure"
	defer func() {
		e.DurationMS = time.Since(start).Milliseconds()
		if err := g.append(e); err != nil {
			slog.Error("completion audit write failed; accepted event remains", "request_id", e.RequestID)
		}
	}()
	ctx, cancel := context.WithTimeout(r.Context(), g.cfg.Timeout())
	defer cancel()
	q.fields["model"], _ = json.Marshal(n.Config.UpstreamModel)
	body, _ := json.Marshal(q.fields)
	url := n.EndpointPath("/v1/messages")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		anthropicError(w, 500, "Cannot construct upstream request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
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
		anthropicError(w, e.Status, "Inference unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		failed = resp.StatusCode >= 500
		e.Outcome = "upstream_rejected"
		anthropicError(w, 502, "Inference engine rejected request")
		return
	}
	if q.stream {
		g.streamMessages(w, resp, q.model, &e, &failed)
		if ctx.Err() != nil {
			failed = false
			e.Outcome = "timeout_or_cancelled"
		}
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	if err != nil || len(data) > 16<<20 {
		anthropicError(w, 502, "Invalid inference response")
		return
	}
	data, err = normalizeMessage(data, q.model, &e)
	if err != nil {
		failed = true
		anthropicError(w, 502, "Invalid inference response")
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

func readUsage(raw json.RawMessage, e *event.Event) {
	var u struct {
		In  *int64 `json:"input_tokens"`
		Out *int64 `json:"output_tokens"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &u) == nil {
		if u.In != nil {
			e.PromptTokens = u.In
		}
		if u.Out != nil {
			e.CompletionTokens = u.Out
		}
	}
}

// normalizeMessage rewrites the model of a non-streaming message and reads usage.
func normalizeMessage(data []byte, model string, e *event.Event) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return nil, errors.New("invalid message")
	}
	if _, ok := obj["error"]; ok || string(obj["type"]) != `"message"` {
		return nil, errors.New("upstream error")
	}
	readUsage(obj["usage"], e)
	obj["model"], _ = json.Marshal(model)
	return json.Marshal(obj)
}

// normalizeEvent processes one SSE data payload: model rewrite in message_start, usage accounting.
func normalizeEvent(data string, model string, e *event.Event) (string, string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &obj); err != nil || obj == nil {
		return "", "", errors.New("invalid event")
	}
	var typ string
	_ = json.Unmarshal(obj["type"], &typ)
	switch typ {
	case "error":
		return "", typ, errors.New("upstream error")
	case "message_start":
		var m map[string]json.RawMessage
		if json.Unmarshal(obj["message"], &m) != nil || m == nil {
			return "", typ, errors.New("invalid message_start")
		}
		readUsage(m["usage"], e)
		m["model"], _ = json.Marshal(model)
		obj["message"], _ = json.Marshal(m)
	case "message_delta":
		readUsage(obj["usage"], e)
	}
	out, err := json.Marshal(obj)
	return string(out), typ, err
}

func (g *Gateway) streamMessages(w http.ResponseWriter, resp *http.Response, model string, e *event.Event, failed *bool) {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		*failed = true
		anthropicError(w, 502, "Expected SSE response")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var name, data strings.Builder
	begun, stopped := false, false
	flush := func() error {
		if data.Len() == 0 {
			name.Reset()
			return nil
		}
		out, typ, err := normalizeEvent(strings.TrimSuffix(data.String(), "\n"), model, e)
		if err != nil {
			return err
		}
		if typ == "message_stop" {
			stopped = true
		}
		evName := strings.TrimSuffix(name.String(), "\n")
		name.Reset()
		data.Reset()
		begun = true
		if err := rc.SetWriteDeadline(time.Now().Add(15 * time.Second)); err != nil {
			return err
		}
		if evName != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", evName); err != nil {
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
			if streamErr = flush(); streamErr != nil || stopped {
				goto done
			}
		case strings.HasPrefix(line, "event:"):
			name.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "event:")))
			name.WriteByte('\n')
		case strings.HasPrefix(line, "data:"):
			if data.Len()+len(line) > 1<<20 {
				streamErr = errors.New("event too large")
				goto done
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			data.WriteByte('\n')
		}
	}
	if streamErr == nil {
		streamErr = scanner.Err()
	}
done:
	if stopped && streamErr == nil {
		e.Type = "inference.completed"
		e.Status = 200
		e.Outcome = "completed"
		return
	}
	*failed = true
	e.Outcome = "stream_interrupted"
	if !begun {
		anthropicError(w, 502, "Inference stream interrupted")
		return
	}
	e.Status = 200
	_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"Inference stream interrupted\"}}\n\n")
	_ = rc.Flush()
}
