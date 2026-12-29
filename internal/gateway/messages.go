package gateway

// Anthropic Messages API (POST /v1/messages) so that tools such as Claude Code
// can use the gateway. count_tokens answers with a character-based estimate.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"net/http"
	"slices"
	"strings"
	"time"
)

var anthropicFields = map[string]bool{"model": true, "messages": true, "system": true, "max_tokens": true, "tools": true,
	"tool_choice": true, "stream": true, "temperature": true, "top_p": true, "stop_sequences": true, "metadata": true}

// anthropicDropped lists fields that clients such as Claude Code send routinely but that a
// local engine cannot honour (hosted-only features). Any other unknown top-level field is
// dropped the same way; only fields inside messages and content blocks stay strict.
var anthropicDropped = []string{"metadata", "thinking", "context_management", "service_tier", "top_k", "output_config"}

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

// anthropicParamWriter adds the offending field as `param`, like the OpenAI path; empty param is omitted.
func anthropicParamWriter(param string) errorWriter {
	return func(w http.ResponseWriter, status int, code, msg string) {
		setErrorCode(w, code)
		body := map[string]any{"type": anthropicErrType(status), "message": msg}
		if param != "" {
			body["param"] = param
		}
		writeJSON(w, status, map[string]any{"type": "error", "error": body})
	}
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
	out, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]any{"type": anthropicErrType(a.status), "message": v.Error.Message},
	})
	_, err := a.ResponseWriter.Write(append(out, '\n'))
	return len(b), err
}

func (g *Gateway) rejectA(w http.ResponseWriter, e event.Event, status int, code, msg string) {
	g.rejectWith(anthropicCodeless, w, e, status, code, msg)
}

func anthropicCodeless(w http.ResponseWriter, status int, code, msg string) {
	setErrorCode(w, code)
	anthropicError(w, status, msg)
}

func (g *Gateway) countTokens(w http.ResponseWriter, r *http.Request) {
	e, ok := g.identify(&anthropicWriter{ResponseWriter: w, status: 200}, r)
	if !ok {
		return
	}
	if ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]; ct != "application/json" {
		g.rejectA(w, e, 415, "invalid_content_type", "Content-Type application/json erforderlich (curl: -H 'Content-Type: application/json')")
		return
	}
	q, err := decodeAnthropicBody(w, r, g.cfg, true)
	if err != nil {
		status := 400
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = 413
		}
		param, msg := paramOf(err)
		g.rejectWith(anthropicParamWriter(param), w, e, status, "invalid_request", msg)
		return
	}
	chars := 0
	for _, k := range []string{"system", "messages", "tools"} {
		chars += textChars(q.fields[k])
	}
	// An estimate, not the engine's tokenizer: no node is occupied for a count.
	n := int64(max(1, chars/4))
	e.Model, e.Type, e.Status, e.PromptTokens = q.model, "tokens.counted", 200, &n
	if err = g.append(e); err != nil {
		anthropicCodeless(w, 503, "audit_unavailable", "Audit-Speicher nicht verfügbar")
		return
	}
	writeJSON(w, 200, map[string]int64{"input_tokens": n})
}

// bearerOrAPIKey returns the presented API key: Bearer everywhere, x-api-key (Anthropic SDKs)
// on the Messages endpoints only.
func bearerOrAPIKey(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	if strings.HasPrefix(r.URL.Path, "/v1/messages") {
		return r.Header.Get("x-api-key")
	}
	return ""
}

// Allowed keys per content block type; cache_control is accepted (and ignored by the engine).
var anthropicBlockKeys = map[string][]string{
	"text":        {"type", "text", "cache_control"},
	"image":       {"type", "source", "cache_control"},
	"tool_use":    {"type", "id", "name", "input", "cache_control"},
	"tool_result": {"type", "tool_use_id", "content", "is_error", "cache_control"},
	// Accepted in assistant messages only (Claude Code echoes them back on later turns) and
	// dropped before forwarding: the engine does not need earlier reasoning.
	"thinking":          {"type", "thinking", "signature"},
	"redacted_thinking": {"type", "data"},
}

const maxContentDepth = 3

// errEmptyAfterThinking marks a message that held only thinking blocks; the caller drops it.
var errEmptyAfterThinking = errors.New("message holds only thinking blocks")

// validAnthropicContent validates a string or block array recursively. tool_result.content is
// limited to text blocks; image/document blocks are rejected there.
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
		if err := validAnthropicBlock(b, allowed, depth); err != nil {
			return err
		}
	}
	return nil
}

// validAnthropicBlock checks one content block: its type, its allowed keys and the fields that type requires.
func validAnthropicBlock(b map[string]json.RawMessage, allowed map[string]bool, depth int) error {
	var typ string
	if json.Unmarshal(b["type"], &typ) != nil || !allowed[typ] {
		return errors.New("unsupported content block type (only text, image, tool_use, tool_result)")
	}
	for k := range b {
		if !slices.Contains(anthropicBlockKeys[typ], k) {
			return errors.New("unsupported block field " + k)
		}
	}
	if cc, ok := b["cache_control"]; ok && !isJSONObject(cc) {
		return errors.New("invalid cache_control")
	}
	return validBlockFields(typ, b, depth)
}

// validBlockFields checks the required fields of one block type.
func validBlockFields(typ string, b map[string]json.RawMessage, depth int) error {
	switch typ {
	case "text":
		var s string
		if json.Unmarshal(b["text"], &s) != nil {
			return errors.New("text block needs string text")
		}
	case "image":
		return validAnthropicImage(b)
	case "thinking":
		var s string
		if json.Unmarshal(b["thinking"], &s) != nil {
			return errors.New("thinking block needs string thinking")
		}
	case "redacted_thinking":
		var s string
		if json.Unmarshal(b["data"], &s) != nil {
			return errors.New("redacted_thinking block needs string data")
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
				return nil
			}
			if err := validAnthropicContent(c, map[string]bool{"text": true}, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// Typed shapes of the forwarded Anthropic request. Everything is decoded with
// DisallowUnknownFields and re-marshalled, so only these keys can reach the engine.
type aMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type aCache struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

// aBlock is the union of the allowed content blocks; validAnthropicContent has already
// checked which keys belong to which block type.
type aBlock struct {
	Type         string          `json:"type"`
	Text         *string         `json:"text,omitempty"`
	ID           string          `json:"id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Input        json.RawMessage `json:"input,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	Content      json.RawMessage `json:"content,omitempty"`
	IsError      *bool           `json:"is_error,omitempty"`
	CacheControl *aCache         `json:"cache_control,omitempty"`
	Thinking     *string         `json:"thinking,omitempty"`
	Signature    *string         `json:"signature,omitempty"`
	Data         *string         `json:"data,omitempty"`
	Source       json.RawMessage `json:"source,omitempty"`
}

type aTool struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema"`
	Type         string          `json:"type,omitempty"`
	CacheControl *aCache         `json:"cache_control,omitempty"`
	DeferLoading json.RawMessage `json:"defer_loading,omitempty"` // Claude Code tool search; never forwarded
}

type aToolChoice struct {
	Type                   string `json:"type"`
	Name                   string `json:"name,omitempty"`
	DisableParallelToolUse *bool  `json:"disable_parallel_tool_use,omitempty"`
}

// strictDecode unmarshals exactly one JSON value and rejects unknown fields at every level.
func strictDecode(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return errors.New("trailing JSON")
	}
	return nil
}

// rebuildContent validates a message/system/tool_result content value and returns it rebuilt
// from typed structs (a string is returned as is).
func rebuildContent(raw json.RawMessage, allowed map[string]bool, depth int) (json.RawMessage, error) {
	if err := validAnthropicContent(raw, allowed, depth); err != nil {
		return nil, err
	}
	t := bytes.TrimSpace(raw)
	if t[0] == '"' {
		return t, nil
	}
	var blocks []aBlock
	if err := strictDecode(t, &blocks); err != nil {
		return nil, err
	}
	kept := blocks[:0]
	for _, b := range blocks { // thinking blocks are validated, then dropped
		if b.Type != "thinking" && b.Type != "redacted_thinking" {
			kept = append(kept, b)
		}
	}
	blocks = kept
	if len(blocks) == 0 {
		return nil, errEmptyAfterThinking
	}
	for i := range blocks {
		if blocks[i].Type != "tool_result" || len(blocks[i].Content) == 0 || isNull(blocks[i].Content) ||
			string(bytes.TrimSpace(blocks[i].Content)) == "[]" {
			continue
		}
		c, err := rebuildContent(blocks[i].Content, map[string]bool{"text": true}, depth+1)
		if err != nil {
			return nil, err
		}
		blocks[i].Content = c
	}
	return marshalRaw(blocks)
}

func nameOf(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

type anthropicReq struct {
	model     string
	stream    bool
	fields    map[string]json.RawMessage
	hasImages bool
	ignored   []string // dropped top-level field names for the audit, never values
}

// decodeAnthropic parses and validates a /v1/messages body; errors are never echoed to clients.
func decodeAnthropic(w http.ResponseWriter, r *http.Request, c config.Config) (anthropicReq, error) {
	return decodeAnthropicBody(w, r, c, false)
}

// decodeAnthropicBody is decodeAnthropic; countOnly waives max_tokens, which count_tokens does not carry.
func decodeAnthropicBody(w http.ResponseWriter, r *http.Request, c config.Config, countOnly bool) (anthropicReq, error) {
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
	steps := []struct {
		param string
		run   func() error
	}{
		{"", q.checkFields}, {"system", q.checkSystem}, {"messages", q.checkMessages},
		{"max_tokens", func() error {
			if countOnly {
				return nil
			}
			return q.checkLimits(c)
		}}, {"stop_sequences", q.checkSampling}, {"tools", q.checkTools}, {"tool_choice", q.checkToolChoice},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			var fe *fieldError
			if step.param != "" && !errors.As(err, &fe) {
				err = badField(step.param)
			}
			return q, err
		}
	}
	return q, nil
}

func (q *anthropicReq) checkFields() error {
	for k := range q.fields {
		if !anthropicFields[k] || slices.Contains(anthropicDropped, k) { // metadata may carry user identifiers: never forward
			q.ignored = append(q.ignored, auditFieldName(k))
			delete(q.fields, k)
		}
	}
	slices.Sort(q.ignored)
	if json.Unmarshal(q.fields["model"], &q.model) != nil || !config.ValidID(q.model) {
		return badField("model")
	}
	return nil
}

func (q *anthropicReq) checkMessages() error {
	var msgs []aMessage
	if strictDecode(q.fields["messages"], &msgs) != nil || len(msgs) == 0 || len(msgs) > 1024 {
		return errors.New("1-1024 messages required")
	}
	kept := msgs[:0]
	var system []json.RawMessage
	for i, m := range msgs {
		if m.Role == "system" {
			c, err := rebuildContent(m.Content, map[string]bool{"text": true}, 0)
			if err != nil {
				return badField(fmt.Sprintf("messages[%d]", i))
			}
			system = append(system, c)
			continue
		}
		c, err := rebuildMessage(m)
		if err != nil {
			return badField(fmt.Sprintf("messages[%d]", i))
		}
		m.Content = c
		q.hasImages = q.hasImages || hasImageBlock(c)
		kept = append(kept, m)
	}
	if len(kept) == 0 {
		return errors.New("1-1024 messages required")
	}
	q.fields["messages"], _ = marshalRaw(kept)
	q.appendSystem(system)
	return nil
}

// appendSystem puts role:"system" messages behind the top-level system prompt, in message order,
// so the explicit system field always comes first.
func (q *anthropicReq) appendSystem(extra []json.RawMessage) {
	if len(extra) == 0 {
		return
	}
	var blocks []json.RawMessage
	for _, raw := range append([]json.RawMessage{q.fields["system"]}, extra...) {
		var text string
		switch {
		case len(raw) == 0:
		case json.Unmarshal(raw, &text) == nil:
			b, _ := marshalRaw(map[string]string{"type": "text", "text": text})
			blocks = append(blocks, b)
		default:
			var bs []json.RawMessage
			_ = json.Unmarshal(raw, &bs)
			blocks = append(blocks, bs...)
		}
	}
	q.fields["system"], _ = marshalRaw(blocks)
}

// rebuildMessage validates one message and returns its sanitized content.
func rebuildMessage(m aMessage) (json.RawMessage, error) {
	if m.Role != "user" && m.Role != "assistant" {
		return nil, errors.New("role must be user or assistant")
	}
	allowed := map[string]bool{"text": true, "tool_use": true, "tool_result": true}
	if m.Role == "user" {
		allowed["image"] = true
	}
	if m.Role == "assistant" {
		allowed["thinking"], allowed["redacted_thinking"] = true, true
	}
	c, err := rebuildContent(m.Content, allowed, 0)
	if errors.Is(err, errEmptyAfterThinking) {
		// Keep the turn with empty text instead of dropping it: removing it would put
		// two user turns next to each other, which strict chat templates reject.
		return json.RawMessage(`""`), nil
	}
	return c, err
}

func (q *anthropicReq) checkSystem() error {
	raw, ok := q.fields["system"]
	if !ok {
		return nil
	}
	c, err := rebuildContent(raw, map[string]bool{"text": true}, 0)
	if err != nil {
		return err
	}
	q.fields["system"] = c
	return nil
}

func (q *anthropicReq) checkLimits(c config.Config) error {
	var mt int
	if json.Unmarshal(q.fields["max_tokens"], &mt) != nil || mt < 1 || mt > c.MaxOutputTokens {
		return errors.New("max_tokens required and within configured range")
	}
	if raw, ok := q.fields["stream"]; ok && json.Unmarshal(raw, &q.stream) != nil {
		return badField("stream")
	}
	return nil
}

func (q *anthropicReq) checkSampling() error {
	for _, f := range []struct {
		k  string
		hi float64
	}{{"temperature", 1}, {"top_p", 1}} {
		if raw, ok := q.fields[f.k]; ok {
			var x float64
			if json.Unmarshal(raw, &x) != nil || x < 0 || x > f.hi {
				return badField(f.k)
			}
		}
	}
	if raw, ok := q.fields["stop_sequences"]; ok {
		var s []string
		if json.Unmarshal(raw, &s) != nil || len(s) > 4 {
			return errors.New("invalid stop_sequences")
		}
	}
	return nil
}

func (q *anthropicReq) checkTools() error {
	raw, ok := q.fields["tools"]
	if !ok {
		return nil
	}
	var tools []aTool
	if strictDecode(raw, &tools) != nil || len(tools) > 128 {
		return errors.New("invalid tools")
	}
	for i, t := range tools {
		tools[i].DeferLoading = nil
		if !toolNameRE.MatchString(t.Name) || (t.Type != "" && t.Type != "custom") || !isJSONObject(t.InputSchema) {
			return errors.New("invalid tool definition")
		}
	}
	q.fields["tools"], _ = marshalRaw(tools)
	return nil
}

func (q *anthropicReq) checkToolChoice() error {
	raw, ok := q.fields["tool_choice"]
	if !ok {
		return nil
	}
	var tc aToolChoice
	if strictDecode(raw, &tc) != nil || (tc.Type != "auto" && tc.Type != "any" && tc.Type != "none" && tc.Type != "tool") ||
		(tc.Type == "tool" && !toolNameRE.MatchString(tc.Name)) {
		return errors.New("invalid tool_choice")
	}
	q.fields["tool_choice"], _ = marshalRaw(tc)
	return nil
}

func (g *Gateway) messages(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	e, ok := g.identify(&anthropicWriter{ResponseWriter: w, status: 200}, r)
	if !ok {
		return
	}
	if ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]; ct != "application/json" {
		g.rejectA(w, e, 415, "invalid_content_type", "Content-Type application/json erforderlich (curl: -H 'Content-Type: application/json')")
		return
	}
	q, err := decodeAnthropic(w, r, g.cfg)
	if err != nil {
		status := 400
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = 413
		}
		// Only a validated field name is returned, never the detailed reason or a client-supplied value.
		param, msg := paramOf(err)
		g.rejectWith(anthropicParamWriter(param), w, e, status, "invalid_request", msg)
		return
	}
	e.Model, e.IgnoredFields = q.model, strings.Join(capIgnored(q.ignored), ",")
	if !g.pool.Has(q.model) {
		g.rejectA(w, e, 404, "model_not_found", g.unknownModelMsg())
		return
	}
	if q.hasImages && !g.checkVision(w, e, q.model, true) {
		return
	}
	g.forward(w, r, e, start, q.model, q.stream, q.hasImages, func(upstream string) []byte {
		q.fields["model"], _ = marshalRaw(upstream)
		body, _ := marshalRaw(q.fields)
		return body
	}, g.anthropicDialect())
}

func (g *Gateway) anthropicDialect() dialect {
	return dialect{
		path:      "/v1/messages",
		writeErr:  anthropicCodeless,
		normalize: normalizeMessage,
		event: func(name, data, model string, e *event.Event) (string, string, bool, error) {
			out, typ, err := normalizeEvent(data, model, e)
			if name == "" && sseNameRE.MatchString(typ) {
				name = typ // upstream name missing or invalid: the data's own type is authoritative
			}
			return name, out, typ == "message_stop", err
		},
		streamErr: "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"Inferenz-Stream unterbrochen\"}}\n\n",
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
