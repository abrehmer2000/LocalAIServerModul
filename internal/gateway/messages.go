package gateway

// Anthropic Messages API (POST /v1/messages) so that tools such as Claude Code
// can use the gateway. POST /v1/messages/count_tokens is intentionally not
// implemented and answers 404 in Anthropic error shape.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"log/slog"
	"net/http"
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

// Allowed keys per content block type; cache_control is accepted (and ignored by the engine).
var anthropicBlockKeys = map[string][]string{
	"text":        {"type", "text", "cache_control"},
	"tool_use":    {"type", "id", "name", "input", "cache_control"},
	"tool_result": {"type", "tool_use_id", "content", "is_error", "cache_control"},
}

const maxContentDepth = 3

// validAnthropicContent validates a string or block array recursively. tool_result.content is
// limited to text blocks; image/document blocks are rejected at every level.
func validAnthropicContent(raw json.RawMessage, allowed map[string]bool, depth int) error {
	t := bytes.TrimSpace(raw)
	if len(t) > 0 && t[0] == '"' {
		return nil
	}
	var blocks []map[string]json.RawMessage
	if depth > maxContentDepth || json.Unmarshal(t, &blocks) != nil || len(blocks) == 0 {
		return errors.New("content must be string or non-empty block array")
	}
	for _, b := range blocks {
		var typ string
		if json.Unmarshal(b["type"], &typ) != nil || !allowed[typ] {
			return errors.New("unsupported content block type (only text, tool_use, tool_result)")
		}
		for k := range b {
			if !slices.Contains(anthropicBlockKeys[typ], k) {
				return errors.New("unsupported block field " + k)
			}
		}
		if cc, ok := b["cache_control"]; ok && !isJSONObject(cc) {
			return errors.New("invalid cache_control")
		}
		switch typ {
		case "text":
			var s string
			if json.Unmarshal(b["text"], &s) != nil {
				return errors.New("text block needs string text")
			}
		case "tool_use":
			var s string
			if json.Unmarshal(b["id"], &s) != nil || s == "" || !toolNameRE.MatchString(nameOf(b["name"])) || !isJSONObject(b["input"]) {
				return errors.New("invalid tool_use block")
			}
		case "tool_result":
			var s string
			if json.Unmarshal(b["tool_use_id"], &s) != nil || s == "" {
				return errors.New("invalid tool_result block")
			}
			if c, ok := b["content"]; ok && !isNull(c) {
				if tc := bytes.TrimSpace(c); len(tc) > 0 && tc[0] == '[' && string(tc) == "[]" {
					continue
				}
				if err := validAnthropicContent(c, map[string]bool{"text": true}, depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func nameOf(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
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
		if err := validAnthropicContent(m.Content, map[string]bool{"text": true, "tool_use": true, "tool_result": true}, 0); err != nil {
			return q, err
		}
	}
	if raw, ok := q.fields["system"]; ok {
		if err := validAnthropicContent(raw, map[string]bool{"text": true}, 0); err != nil {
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
		// The detailed reason is deliberately not returned (uniform with /v1/chat/completions).
		g.rejectA(w, e, status, "invalid_request", genericInvalid)
		return
	}
	e.Model = q.model
	if !g.pool.Has(q.model) {
		g.rejectA(w, e, 404, "model_not_found", "Unknown model")
		return
	}
	g.forward(w, r, e, start, q.model, q.stream, func(upstream string) []byte {
		q.fields["model"], _ = json.Marshal(upstream)
		body, _ := json.Marshal(q.fields)
		return body
	}, g.anthropicDialect())
}

func (g *Gateway) anthropicDialect() dialect {
	return dialect{
		path:      "/v1/messages",
		writeErr:  func(w http.ResponseWriter, status int, _, msg string) { anthropicError(w, status, msg) },
		reject:    g.rejectA,
		normalize: normalizeMessage,
		event: func(name, data, model string, e *event.Event) (string, string, bool, error) {
			out, typ, err := normalizeEvent(data, model, e)
			return name, out, typ == "message_stop", err
		},
		streamErr: "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"Inference stream interrupted\"}}\n\n",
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
