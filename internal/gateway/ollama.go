package gateway

// Minimal Ollama API (/api/chat, /api/generate, /api/embed, /api/tags, /api/version): each call is translated into the
// OpenAI chat or embeddings handler, so keys, fair queue and audit are the same code path.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// Version is reported by GET /api/version; the release build may override it with -ldflags.
var Version = "dev"

const ollamaManageMsg = "In KI-Basis über das Dashboard verwalten"

type ollamaRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string   `json:"role"`
		Content string   `json:"content"`
		Images  []string `json:"images"`
	} `json:"messages"`
	Prompt  string          `json:"prompt"`
	System  string          `json:"system"`
	Images  []string        `json:"images"`
	Input   json.RawMessage `json:"input"`
	Stream  *bool           `json:"stream"`
	Format  json.RawMessage `json:"format"`
	Tools   json.RawMessage `json:"tools"`
	Options struct {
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

// ollamaBody translates an Ollama request into the OpenAI body for kind (chat, generate or embed).
func ollamaBody(kind string, raw []byte) (body []byte, model string, err error) {
	var v ollamaRequest
	if err = json.Unmarshal(raw, &v); err != nil {
		return nil, "", badField("body")
	}
	if kind == "embed" {
		body, _ = marshalRaw(map[string]any{"model": v.Model, "input": v.Input})
		return body, v.Model, nil
	}
	if t := strings.TrimSpace(string(v.Tools)); t != "" && t != "null" && t != "[]" {
		return nil, "", &fieldError{param: "tools", msg: "Werkzeugaufrufe nur über /v1/chat/completions"}
	}
	type msg struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	var msgs []msg
	if kind == "generate" {
		if v.System != "" {
			msgs = append(msgs, msg{"system", v.System})
		}
		msgs = append(msgs, msg{"user", ollamaContent(v.Prompt, v.Images)})
	}
	for _, m := range v.Messages {
		msgs = append(msgs, msg{m.Role, ollamaContent(m.Content, m.Images)})
	}
	o := v.Options
	req := map[string]any{"model": v.Model, "messages": msgs, "stream": v.Stream == nil || *v.Stream}
	set := func(k string, p any, ok bool) {
		if ok {
			req[k] = p
		}
	}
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
	return body, v.Model, nil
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
	prompt      int
	eval        int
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
		Message      struct{ Content string } `json:"message"`
		Delta        struct{ Content string } `json:"delta"`
		FinishReason *string                  `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		Prompt     int `json:"prompt_tokens"`
		Completion int `json:"completion_tokens"`
	} `json:"usage"`
}

func (o *ollamaWriter) streamLine(data string) error {
	if data == "[DONE]" {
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
	case o.kind == "embed":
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
		out = map[string]any{"model": o.model, "embeddings": vecs}
		if a.Usage != nil {
			out["prompt_eval_count"] = a.Usage.Prompt
		}
	default:
		text := ""
		if len(a.Choices) > 0 {
			text = a.Choices[0].Message.Content
			o.setReason(a.Choices[0].FinishReason)
		}
		if a.Usage != nil {
			o.prompt, o.eval = a.Usage.Prompt, a.Usage.Completion
		}
		out["model"], out["created_at"] = o.model, time.Now().UTC().Format(time.RFC3339Nano)
		if o.kind == "chat" {
			out["message"] = map[string]string{"role": "assistant", "content": text}
		} else {
			out["response"] = text
		}
		out["done"], out["done_reason"], out["prompt_eval_count"], out["eval_count"] = true, o.reason, o.prompt, o.eval
	}
	o.ResponseWriter.WriteHeader(o.status)
	_ = json.NewEncoder(o.ResponseWriter).Encode(out)
}

// ollama serves one translated endpoint; kind is chat, generate or embed.
func (g *Gateway) ollama(kind string) http.HandlerFunc {
	target, handler := "/v1/chat/completions", g.chat
	if kind == "embed" {
		target, handler = pathEmbeddings, g.embeddings
	}
	return g.track(func(w http.ResponseWriter, r *http.Request) {
		ow := &ollamaWriter{ResponseWriter: w, kind: kind}
		defer ow.finish()
		raw, err := io.ReadAll(http.MaxBytesReader(ow, r.Body, g.cfg.MaxBodyBytes))
		var body []byte
		if err == nil {
			body, ow.model, err = ollamaBody(kind, raw)
		}
		if err != nil {
			e, ok := g.identify(ow, r) // a bad body must not be answered before the key is checked
			if ok {
				g.rejectBody(ow, e, err)
			}
			return
		}
		r2, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, target, bytes.NewReader(body))
		r2.Header = r.Header.Clone()
		r2.Header.Set("Content-Type", "application/json")
		r2.RemoteAddr = r.RemoteAddr
		handler(ow, r2)
	})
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
	for _, m := range g.pool.Models() {
		models = append(models, map[string]any{
			"name": m, "model": m, "modified_at": "1970-01-01T00:00:00Z", "size": 0, "digest": "", "details": map[string]string{"format": "gguf"},
		})
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

func (g *Gateway) ollamaVersion(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.identify(w, r); ok {
		writeJSON(w, 200, map[string]string{"version": Version + " (ki-basis)"})
	}
}

func (g *Gateway) ollamaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/version", g.ollamaVersion)
	mux.HandleFunc("GET /api/tags", g.ollamaTags)
	mux.HandleFunc("POST /api/chat", g.ollama("chat"))
	mux.HandleFunc("POST /api/generate", g.ollama("generate"))
	mux.HandleFunc("POST /api/embed", g.ollama("embed"))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 404, map[string]string{"error": ollamaManageMsg})
	})
}
