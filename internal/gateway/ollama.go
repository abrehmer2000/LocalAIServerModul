package gateway

// Minimal Ollama API (/api/chat, /api/generate, /api/embed, /api/embeddings, /api/tags, /api/show, /api/ps, /api/version):
// each call is translated into the OpenAI chat or embeddings handler, so keys, fair queue and audit are the same code path.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

// Version is reported by GET /api/version; the release build may override it with -ldflags.
var Version = "dev"

const ollamaManageMsg = "Modellverwaltung erfolgt im KI-Basis-Dashboard."

type ollamaRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role      string           `json:"role"`
		Content   string           `json:"content"`
		Images    []string         `json:"images"`
		ToolName  string           `json:"tool_name"`
		ToolCalls []ollamaToolCall `json:"tool_calls"`
	} `json:"messages"`
	Prompt string          `json:"prompt"`
	System string          `json:"system"`
	Images []string        `json:"images"`
	Input  json.RawMessage `json:"input"`
	// KeepAlive is a duration string ("10m"), seconds as a number, or a negative number for "forever".
	KeepAlive json.RawMessage `json:"keep_alive"`
	Stream    *bool           `json:"stream"`
	Format    json.RawMessage `json:"format"`
	Tools     json.RawMessage `json:"tools"`
	Options   struct {
		Temperature      *float64        `json:"temperature"`
		TopP             *float64        `json:"top_p"`
		TopK             *int            `json:"top_k"`
		MinP             *float64        `json:"min_p"`
		NumPredict       int             `json:"num_predict"`
		Stop             json.RawMessage `json:"stop"`
		Seed             *int64          `json:"seed"`
		RepeatPenalty    *float64        `json:"repeat_penalty"`
		PresencePenalty  *float64        `json:"presence_penalty"`
		FrequencyPenalty *float64        `json:"frequency_penalty"`
	} `json:"options"`
}

// ollamaToolCall is a tool call in Ollama's shape: arguments are a JSON object, not a string.
type ollamaToolCall struct {
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

type openAIMessage struct {
	Role       string `json:"role"`
	Content    any    `json:"content"`
	ToolCalls  []any  `json:"tool_calls,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
}

// ollamaMessages builds the OpenAI messages; for generate the prompt (and system text) become messages.
func ollamaMessages(kind string, v *ollamaRequest) []openAIMessage {
	var msgs []openAIMessage
	if kind == "generate" {
		if v.System != "" {
			msgs = append(msgs, openAIMessage{Role: "system", Content: v.System})
		}
		msgs = append(msgs, openAIMessage{Role: "user", Content: ollamaContent(v.Prompt, v.Images)})
	}
	// Ollama tool results carry no id: pair each with the oldest unanswered call (preferring the same name).
	type pending struct{ id, name string }
	var open []pending
	for _, m := range v.Messages {
		out := openAIMessage{Role: m.Role, Content: ollamaContent(m.Content, m.Images)}
		for _, c := range m.ToolCalls {
			id := "call_" + strconv.Itoa(len(msgs)) + "_" + strconv.Itoa(len(out.ToolCalls))
			args := string(c.Function.Arguments)
			if !json.Valid(c.Function.Arguments) {
				args = "{}"
			}
			open = append(open, pending{id, c.Function.Name})
			out.ToolCalls = append(out.ToolCalls, map[string]any{"id": id, "type": "function",
				"function": map[string]string{"name": c.Function.Name, "arguments": args}})
		}
		if m.Role == "tool" && len(open) > 0 {
			i := max(slices.IndexFunc(open, func(p pending) bool { return p.name == m.ToolName }), 0)
			out.ToolCallID = open[i].id
			open = slices.Delete(open, i, i+1)
		}
		msgs = append(msgs, out)
	}
	return msgs
}

// keepAliveSeconds turns an Ollama keep_alive into seconds to keep an on-demand model loaded. Empty and invalid values
// give 0 (ignored), negative ("forever") and huge values are capped. An explicit 0 means "unload now" and gives
// management.KeepAliveUnload; the agent applies that to on-demand models only.
func keepAliveSeconds(raw json.RawMessage) int {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0
	}
	var secs float64
	switch x := v.(type) {
	case float64:
		secs = x
	case string:
		if d, err := time.ParseDuration(strings.TrimSpace(x)); err == nil {
			secs = d.Seconds()
		} else if secs, err = strconv.ParseFloat(strings.TrimSpace(x), 64); err != nil {
			return 0
		}
	default:
		return 0
	}
	switch {
	case secs != secs: // NaN
		return 0
	case secs == 0:
		return management.KeepAliveUnload
	case secs < 0 || secs > management.MaxKeepAliveSeconds:
		return management.MaxKeepAliveSeconds
	}
	return int(math.Ceil(secs))
}

// ollamaBody translates an Ollama request into the OpenAI body for kind (chat, generate or embed).
// resolve maps the name a client sent to the served model; model is the name as sent, for echoing in answers.
// keepAlive is the request's keep_alive in seconds (see keepAliveSeconds). loadOnly marks a chat or generate request
// without prompt or messages: Ollama clients send it to load (or with keep_alive 0 unload) a model, so body then only
// names the model.
func ollamaBody(kind string, raw []byte, resolve func(string) string) (body []byte, model string, keepAlive int, loadOnly bool, err error) {
	var v ollamaRequest
	if err = json.Unmarshal(raw, &v); err != nil {
		return nil, "", 0, false, badField("body")
	}
	model = v.Model
	keepAlive = keepAliveSeconds(v.KeepAlive)
	v.Model = resolve(v.Model)
	switch kind {
	case "embed":
		body, _ = marshalRaw(map[string]any{"model": v.Model, "input": v.Input})
		return body, model, keepAlive, false, nil
	case "embeddings": // old form: one prompt
		body, _ = marshalRaw(map[string]any{"model": v.Model, "input": v.Prompt})
		return body, model, keepAlive, false, nil
	}
	if len(v.Messages) == 0 && v.Prompt == "" && len(v.Images) == 0 {
		body, _ = marshalRaw(map[string]any{"model": v.Model})
		return body, model, keepAlive, true, nil
	}
	msgs := ollamaMessages(kind, &v)
	o := v.Options
	req := map[string]any{"model": v.Model, "messages": msgs, "stream": v.Stream == nil || *v.Stream}
	set := func(k string, p any, ok bool) {
		if ok {
			req[k] = p
		}
	}
	set("tools", v.Tools, len(v.Tools) > 0 && string(v.Tools) != "null" && string(v.Tools) != "[]")
	set("temperature", o.Temperature, o.Temperature != nil)
	set("top_p", o.TopP, o.TopP != nil)
	set("top_k", o.TopK, o.TopK != nil)
	set("min_p", o.MinP, o.MinP != nil)
	set("seed", o.Seed, o.Seed != nil)
	set("repeat_penalty", o.RepeatPenalty, o.RepeatPenalty != nil)
	set("presence_penalty", o.PresencePenalty, o.PresencePenalty != nil)
	set("frequency_penalty", o.FrequencyPenalty, o.FrequencyPenalty != nil)
	set("max_tokens", o.NumPredict, o.NumPredict > 0) // -1 and -2 mean unlimited in Ollama
	set("stop", o.Stop, len(o.Stop) > 0 && string(o.Stop) != "null")
	if f := strings.TrimSpace(string(v.Format)); f == `"json"` {
		req["response_format"] = map[string]string{"type": "json_object"}
	} else if f != "" && f != "null" && f != `""` {
		req["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "schema", "schema": v.Format}}
	}
	body, _ = marshalRaw(req)
	return body, model, keepAlive, false, nil
}

// ollamaContent turns Ollama's bare base64 images into OpenAI data-URI parts, so the normal image checks
// (vision-capable node, user role only) apply unchanged.
func ollamaContent(text string, images []string) any {
	if len(images) == 0 {
		return text
	}
	parts := []any{map[string]string{"type": "text", "text": text}}
	for _, img := range images {
		url := "data:" + imageType(img) + ";base64," + img
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
	}
	return parts
}

// imageType sniffs the media type because Ollama sends images without one.
func imageType(b64 string) string {
	head, _ := base64.StdEncoding.DecodeString(b64[:min(len(b64), 64)&^3])
	return http.DetectContentType(head)
}

// ollamaWriter converts the OpenAI answer of the wrapped handler into Ollama JSON or NDJSON.
type ollamaWriter struct {
	http.ResponseWriter
	kind, model string
	status      int
	stream      bool
	buf         bytes.Buffer // whole body, or the unfinished SSE line when streaming
	reason      string
	unload      string // outcome of an unload request, answered as the extra field ki_unload
	prompt      int
	eval        int
	calls       []ollamaToolCall // tool calls joined by index; streamed ones are sent once at the end
	args        []*strings.Builder
}

func (o *ollamaWriter) Unwrap() http.ResponseWriter { return o.ResponseWriter }

func (o *ollamaWriter) Flush() {
	if o.stream {
		_ = http.NewResponseController(o.ResponseWriter).Flush()
	}
}

func (o *ollamaWriter) WriteHeader(status int) {
	if o.status != 0 {
		return
	}
	o.status = status
	if status < 300 && strings.HasPrefix(o.Header().Get("Content-Type"), "text/event-stream") {
		o.stream = true
		o.Header().Set("Content-Type", "application/x-ndjson")
		o.ResponseWriter.WriteHeader(200)
	}
}

func (o *ollamaWriter) Write(p []byte) (int, error) {
	o.WriteHeader(200)
	o.buf.Write(p)
	if !o.stream {
		return len(p), nil
	}
	for {
		line, err := o.buf.ReadString('\n')
		if err != nil { // incomplete line: keep it for the next write
			o.buf.Reset()
			o.buf.WriteString(line)
			return len(p), nil
		}
		if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:"); ok {
			if werr := o.streamLine(strings.TrimSpace(data)); werr != nil {
				return 0, werr
			}
		}
	}
}

// ollamaLine writes one answer object; content is the text delta of a chat or generate line.
func (o *ollamaWriter) ollamaLine(content string, done bool) error {
	m := map[string]any{"model": o.model, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "done": done}
	if o.kind == "chat" {
		m["message"] = map[string]string{"role": "assistant", "content": content}
	} else {
		m["response"] = content
	}
	if done {
		m["done_reason"], m["prompt_eval_count"], m["eval_count"] = o.reason, o.prompt, o.eval
	}
	return o.line(m)
}

// toolCallLine sends the collected tool calls as one message, like Ollama does when streaming.
func (o *ollamaWriter) toolCallLine() error {
	if len(o.calls) == 0 {
		return nil
	}
	o.fillArgs()
	return o.line(map[string]any{"model": o.model, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "done": false,
		"message": map[string]any{"role": "assistant", "content": "", "tool_calls": o.calls}})
}

// fillArgs turns OpenAI's argument strings into the JSON objects Ollama sends.
func (o *ollamaWriter) fillArgs() {
	for i := range o.calls {
		s := o.args[i].String()
		o.calls[i].Function.Arguments = json.RawMessage("{}")
		if json.Valid([]byte(s)) && strings.HasPrefix(strings.TrimSpace(s), "{") {
			o.calls[i].Function.Arguments = json.RawMessage(s)
		}
	}
}

// openAIToolCall is one tool call (complete in a message, fragment in a stream delta).
type openAIToolCall struct {
	Index    int `json:"index"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func (o *ollamaWriter) addToolFragment(c openAIToolCall) {
	for len(o.calls) <= c.Index && c.Index < 64 {
		o.calls = append(o.calls, ollamaToolCall{})
		o.args = append(o.args, &strings.Builder{})
	}
	if c.Index >= len(o.calls) {
		return
	}
	o.calls[c.Index].Function.Name += c.Function.Name
	o.args[c.Index].WriteString(c.Function.Arguments)
}

func (o *ollamaWriter) line(v any) error {
	b, _ := json.Marshal(v)
	_, err := o.ResponseWriter.Write(append(b, '\n'))
	return err
}

// openAIAnswer is the part of a chat answer or chunk the translation needs.
type openAIAnswer struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Choices []struct {
		Message      answerPart `json:"message"`
		Delta        answerPart `json:"delta"`
		FinishReason *string    `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		Prompt     int `json:"prompt_tokens"`
		Completion int `json:"completion_tokens"`
	} `json:"usage"`
}

type answerPart struct {
	Content   string           `json:"content"`
	ToolCalls []openAIToolCall `json:"tool_calls"`
}

func (o *ollamaWriter) streamLine(data string) error {
	if data == "[DONE]" {
		if err := o.toolCallLine(); err != nil {
			return err
		}
		return o.ollamaLine("", true)
	}
	var a openAIAnswer
	if json.Unmarshal([]byte(data), &a) != nil {
		return nil
	}
	if a.Error != nil {
		return o.line(map[string]string{"error": a.Error.Message})
	}
	if a.Usage != nil {
		o.prompt, o.eval = a.Usage.Prompt, a.Usage.Completion
	}
	for _, c := range a.Choices {
		o.setReason(c.FinishReason)
		for _, t := range c.Delta.ToolCalls {
			o.addToolFragment(t)
		}
		if c.Delta.Content != "" {
			if err := o.ollamaLine(c.Delta.Content, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *ollamaWriter) setReason(r *string) {
	if r != nil {
		o.reason = "stop"
		if *r == "length" {
			o.reason = "length"
		}
	}
}

// embedAnswer translates an embeddings answer: all vectors for /api/embed, the first for the old /api/embeddings.
func (o *ollamaWriter) embedAnswer(usage *struct {
	Prompt     int `json:"prompt_tokens"`
	Completion int `json:"completion_tokens"`
}) map[string]any {
	var d struct {
		Data []struct {
			Embedding json.RawMessage `json:"embedding"`
		} `json:"data"`
	}
	_ = json.Unmarshal(o.buf.Bytes(), &d)
	vecs := make([]json.RawMessage, 0, len(d.Data))
	for _, e := range d.Data {
		vecs = append(vecs, e.Embedding)
	}
	if o.kind == "embeddings" {
		if len(vecs) == 0 {
			return map[string]any{"embedding": json.RawMessage("[]")}
		}
		return map[string]any{"embedding": vecs[0]}
	}
	out := map[string]any{"model": o.model, "embeddings": vecs}
	if usage != nil {
		out["prompt_eval_count"] = usage.Prompt
	}
	return out
}

// finish writes the translated non-streaming answer or the error; streams are already complete.
func (o *ollamaWriter) finish() {
	if o.stream || o.status == 0 {
		return
	}
	o.Header().Set("Content-Type", "application/json")
	out := map[string]any{}
	var a openAIAnswer
	_ = json.Unmarshal(o.buf.Bytes(), &a)
	switch {
	case o.status >= 300:
		msg := strings.TrimSpace(o.buf.String())
		if a.Error != nil {
			msg = a.Error.Message
		}
		out = map[string]any{"error": msg}
	case o.kind == "embed" || o.kind == "embeddings":
		out = o.embedAnswer(a.Usage)
	default:
		text := ""
		if len(a.Choices) > 0 {
			text = a.Choices[0].Message.Content
			o.setReason(a.Choices[0].FinishReason)
			for i, t := range a.Choices[0].Message.ToolCalls {
				t.Index = i
				o.addToolFragment(t)
			}
		}
		if a.Usage != nil {
			o.prompt, o.eval = a.Usage.Prompt, a.Usage.Completion
		}
		out["model"], out["created_at"] = o.model, time.Now().UTC().Format(time.RFC3339Nano)
		if o.kind == "chat" {
			msg := map[string]any{"role": "assistant", "content": text}
			if len(o.calls) > 0 {
				o.fillArgs()
				msg["tool_calls"] = o.calls
			}
			out["message"] = msg
		} else {
			out["response"] = text
		}
		out["done"], out["done_reason"], out["prompt_eval_count"], out["eval_count"] = true, o.reason, o.prompt, o.eval
		if o.unload != "" {
			out["ki_unload"] = o.unload
		}
	}
	o.ResponseWriter.WriteHeader(o.status)
	_ = json.NewEncoder(o.ResponseWriter).Encode(out)
}

// ollama serves one translated endpoint; kind is chat, generate, embed or embeddings (old single-prompt form).
func (g *Gateway) ollama(kind string) http.HandlerFunc {
	target, handler := "/v1/chat/completions", g.chat
	if kind == "embed" || kind == "embeddings" {
		target, handler = pathEmbeddings, g.embeddings
	}
	return g.track(func(w http.ResponseWriter, r *http.Request) {
		ow := &ollamaWriter{ResponseWriter: w, kind: kind}
		defer ow.finish()
		// The key is checked before the body is read, so unauthenticated clients cannot make us buffer it.
		e, key, ok := g.identifyKey(ow, r)
		if !ok {
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(ow, r.Body, g.cfg.MaxBodyBytes))
		var body []byte
		var keepAlive int
		var loadOnly bool
		if err == nil {
			body, ow.model, keepAlive, loadOnly, err = ollamaBody(kind, raw, g.servedName)
		}
		if err != nil {
			g.rejectBody(ow, e, err) // keeps its endpoint label for the metrics
			return
		}
		g.met.endpoints.Delete(e.RequestID) // the inner handler identifies again and registers its own id
		if keepAlive == management.KeepAliveUnload && !key.Admin {
			ow.unload = g.unloadHeldBack(e, ow.model)
		}
		if ow.unload != "" {
			keepAlive = 0 // an ignored unload: a real request still runs, an empty one only answers
			if loadOnly {
				ow.reason = "unload"
				ow.WriteHeader(http.StatusOK)
				return
			}
		}
		r2, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, target, bytes.NewReader(body))
		r2.Header = r.Header.Clone()
		r2.Header.Set("Content-Type", "application/json")
		if keepAlive != 0 {
			r2.Header.Set(management.KeepAliveHeader, strconv.Itoa(keepAlive))
		}
		r2.RemoteAddr = r.RemoteAddr
		h := handler // per request: assigning the shared handler would turn every later request into a load
		if loadOnly {
			ow.reason = "load"
			if keepAlive == management.KeepAliveUnload {
				ow.reason = "unload"
			}
			h = g.loadModel
		}
		h(ow, r2)
	})
}

// unloadHeldBack audits and names why a non-admin unload is ignored ("in_use_by_others" when a colleague used the model
// recently, "rate_limited" when the key asked too often); empty means it goes through. A sole user's unload does.
func (g *Gateway) unloadHeldBack(e event.Event, model string) string {
	now := g.now()
	e.Model = model
	outcome := ""
	switch {
	case g.usage.usedByOthers(model, ownerOf(e), now):
		outcome = "in_use_by_others"
	case !g.unloads.allow(e.KeyID, model, now):
		outcome = "rate_limited"
	default:
		return ""
	}
	g.auditUnload(e, outcome)
	return outcome
}

func (g *Gateway) ollamaTags(w http.ResponseWriter, r *http.Request) {
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	e.Type, e.Status = "models.listed", 200
	if err := g.append(e); err != nil {
		writeJSON(w, 503, map[string]string{"error": "Audit-Speicher nicht verfügbar"})
		return
	}
	models := []map[string]any{}
	served := g.pool.Models()
	for _, m := range served {
		name := ollamaListName(m, served)
		models = append(models, map[string]any{
			"name": name, "model": name, "modified_at": g.modelSince(m), "size": 0, "digest": "",
			"details": map[string]string{"format": "gguf"},
		})
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

// servedName maps "name:latest" to the served "name", as real Ollama treats both as one model. A model that is
// literally served with the suffix keeps its name. An Ollama reference "hf.co/<repo>:<quant>" maps to the alias of
// the approved open-library model (catalog.HubAlias), when that one is served.
func (g *Gateway) servedName(name string) string {
	if alias, ok := catalog.HubAliasOf(name); ok && slices.Contains(g.pool.Models(), alias) {
		return alias
	}
	bare, ok := strings.CutSuffix(name, ":latest")
	if !ok || bare == "" {
		return name
	}
	served := g.pool.Models()
	if slices.Contains(served, name) || !slices.Contains(served, bare) {
		return name
	}
	return bare
}

// ollamaListName is how Ollama lists an untagged model ("gemma3:latest"); clients send that name back.
// A literally served "name:latest" would collide, so then the bare name stays as it is.
func ollamaListName(m string, served []string) string {
	if strings.Contains(m, ":") || slices.Contains(served, m+":latest") {
		return m
	}
	return m + ":latest"
}

// modelSince is the modified_at of a model: when this gateway first listed it. Heartbeats carry no file time or size
// (size stays 0), and a fixed date keeps clients that sort or cache by date from showing 1970.
func (g *Gateway) modelSince(m string) string {
	t, _ := g.modelSeen.LoadOrStore(m, g.now().UTC())
	return t.(time.Time).Format(time.RFC3339)
}

// ollamaManage answers Ollama's model management calls: pull succeeds for served models (nothing is downloaded),
// everything else belongs to the dashboard.
func (g *Gateway) ollamaManage(pull bool) http.HandlerFunc {
	return g.track(func(w http.ResponseWriter, r *http.Request) {
		e, ok := g.identify(w, r) // before the body, like the translated endpoints
		if !ok {
			return
		}
		if !pull {
			writeJSON(w, 403, map[string]string{"error": ollamaManageMsg})
			return
		}
		var v struct {
			Model, Name string
			Stream      *bool
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, g.cfg.MaxBodyBytes))
		if err == nil {
			err = json.Unmarshal(body, &v)
		}
		if err != nil {
			g.rejectBody(w, e, err)
			return
		}
		if v.Model == "" {
			v.Model = v.Name
		}
		v.Model = g.servedName(v.Model)
		if _, hub := catalog.HubAliasOf(v.Model); hub && !slices.Contains(g.pool.Models(), v.Model) {
			// Clients never fetch models on their own: an administrator approves them by hash first.
			writeJSON(w, 403, map[string]string{
				"error": "Modell erst im Dashboard freigeben (Modell von Hugging Face). Clients laden keine Modelle selbst."})
			return
		}
		if !slices.Contains(g.pool.Models(), v.Model) {
			writeJSON(w, 404, map[string]string{
				"error": "Modell \"" + v.Model + "\" ist nicht freigegeben. Modelle werden im KI-Basis-Dashboard installiert."})
			return
		}
		if v.Stream != nil && !*v.Stream {
			writeJSON(w, 200, map[string]string{"status": "success"})
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = io.WriteString(w, "{\"status\":\"pulling manifest\"}\n{\"status\":\"success\"}\n")
	})
}

func (g *Gateway) ollamaVersion(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.identify(w, r); ok {
		writeJSON(w, 200, map[string]string{"version": Version + " (ki-basis)"})
	}
}

// ollamaModels authenticates and audits a model listing like /v1/models; false means an error was already sent.
func (g *Gateway) ollamaModels(w http.ResponseWriter, r *http.Request) bool {
	e, ok := g.identify(w, r)
	if !ok {
		return false
	}
	e.Type, e.Status = "models.listed", 200
	if err := g.append(e); err != nil {
		writeJSON(w, 503, map[string]string{"error": "Audit-Speicher nicht verfügbar"})
		return false
	}
	return true
}

// ollamaShow answers POST /api/show with what clients use to pick features: context length and capabilities.
func (g *Gateway) ollamaShow(w http.ResponseWriter, r *http.Request) {
	var v struct{ Model, Name string }
	if !g.ollamaModels(w, r) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, g.cfg.MaxBodyBytes))
	if err == nil {
		err = json.Unmarshal(body, &v)
	}
	if v.Model == "" {
		v.Model = v.Name
	}
	v.Model = g.servedName(v.Model)
	if err != nil || !slices.Contains(g.pool.Models(), v.Model) {
		writeJSON(w, 404, map[string]string{"error": "Modell nicht gefunden"})
		return
	}
	caps := []string{"completion"}
	switch {
	case g.pool.IsEmbedding(v.Model):
		caps = []string{"embedding"}
	case g.pool.HasVision(v.Model):
		caps = append(caps, "vision")
	}
	info := map[string]any{}
	for _, s := range g.pool.Snapshot() { // per-slot context: the limit one request can use
		if s.Model == v.Model && s.CtxPerSlot > 0 {
			info["general.context_length"] = s.CtxPerSlot
			break
		}
	}
	writeJSON(w, 200, map[string]any{
		"modelfile": "", "parameters": "", "template": "", "capabilities": caps, "model_info": info,
		"modified_at": g.modelSince(v.Model),
		"details": map[string]any{"format": "gguf", "family": v.Model, "families": []string{v.Model}, "parameter_size": "",
			"quantization_level": ""},
	})
}

// ollamaPs lists the models whose engine runs now (on-demand models in standby are only in /api/tags).
func (g *Gateway) ollamaPs(w http.ResponseWriter, r *http.Request) {
	if !g.ollamaModels(w, r) {
		return
	}
	models := []map[string]any{}
	served := g.pool.Models()
	seen := map[string]bool{}
	for _, s := range g.pool.Snapshot() {
		if (s.State == "ready" || s.State == "configured") && s.Running && !seen[s.Model] {
			seen[s.Model] = true
			name := ollamaListName(s.Model, served)
			// Models without an unload time stay loaded until stopped; like Ollama's "forever" that shows as year 2099.
			expires := "2099-01-01T00:00:00Z"
			if s.UnloadAt > 0 {
				expires = time.Unix(s.UnloadAt, 0).UTC().Format(time.RFC3339)
			}
			models = append(models, map[string]any{"name": name, "model": name, "size": s.Size, "digest": "",
				"details": map[string]string{"format": "gguf"}, "expires_at": expires, "size_vram": s.SizeVRAM})
		}
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

// ollamaRoot answers the reachability probe of Ollama clients; browsers (Accept: text/html) still get the dashboard.
// Neither answer contains data, so no key is needed.
func ollamaRoot(dashboard http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept") // the same URL answers differently by Accept, caches must not mix them
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !strings.Contains(r.Header.Get("Accept"), "text/html") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, "Ollama is running")
			}
			return
		}
		dashboard.ServeHTTP(w, r)
	})
}

func (g *Gateway) ollamaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/show", g.ollamaShow)
	mux.HandleFunc("GET /api/ps", g.ollamaPs)
	mux.HandleFunc("POST /api/embeddings", g.ollama("embeddings"))
	mux.HandleFunc("GET /api/version", g.ollamaVersion)
	mux.HandleFunc("GET /api/tags", g.ollamaTags)
	mux.HandleFunc("POST /api/chat", g.ollama("chat"))
	mux.HandleFunc("POST /api/generate", g.ollama("generate"))
	mux.HandleFunc("POST /api/embed", g.ollama("embed"))
	mux.HandleFunc("POST /api/pull", g.ollamaManage(true))
	for _, p := range []string{"delete", "create", "copy", "push"} {
		mux.HandleFunc("/api/"+p, g.ollamaManage(false))
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 404, map[string]string{"error": "Unbekannter Ollama-Endpunkt"})
	})
}
