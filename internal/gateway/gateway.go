// Package gateway implements the deliberately small OpenAI-compatible API surface.
package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"localaiserver/internal/apikey"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/pool"
	"localaiserver/internal/webui"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Auditor persists audit events; a real Append failure (not a timeout, see event.ErrTransient) disables the gateway until restart.
type Auditor interface {
	Append(context.Context, event.Event) error
}

// Gateway serves the inference API, the admin metrics and the status UI.
type Gateway struct {
	cfg         config.Config
	keys        *apikey.Ring
	audit       Auditor
	pool        *pool.Pool
	auditFailed atomic.Bool
	// shutCtx is cancelled by BeginShutdown: queued requests then fail with 503 shutting_down
	// while requests already running may finish.
	shutCtx     context.Context
	shutCancel  context.CancelFunc
	idleTimeout time.Duration
	inflight    inflight
	met         metrics
	statusSeen  sync.Map // key id -> time of the last audited status read
	now         func() time.Time
	modelSeen   sync.Map // model name -> time it was first listed over the Ollama API
	unloads     unloadLimiter
	usage       modelUsage
	authFail    authFailures
}

// New validates c and builds a gateway whose key ring starts with c.Keys; central replaces
// the ring content with the database keys.
func New(c config.Config, a Auditor) (*Gateway, error) {
	if err := c.ValidateWithExternalKeys(); err != nil {
		return nil, err
	}
	p, err := pool.New(c.Nodes)
	if err != nil {
		return nil, err
	}
	p.SetQueueLimits(c.QueueLimits())
	p.SetQueueKeyLimit(c.QueueKeyLimit())
	g := &Gateway{cfg: c, keys: apikey.NewRing(apikey.FromConfig(c.Keys)), audit: a, pool: p, idleTimeout: defaultIdleTimeout, now: time.Now}
	g.met.init()
	g.shutCtx, g.shutCancel = context.WithCancel(context.Background())
	return g, nil
}

// BeginShutdown makes every queued request fail with 503 shutting_down and refuses new
// ones; requests that already hold a node are not interrupted.
func (g *Gateway) BeginShutdown() { g.shutCancel() }

// Keys returns the live key ring that authenticates every request.
func (g *Gateway) Keys() *apikey.Ring { return g.keys }

// Pool returns the node pool the gateway routes into.
func (g *Gateway) Pool() *pool.Pool { return g.pool }

// Close stops accepting queued work and releases the pool.
func (g *Gateway) Close() { g.shutCancel(); g.authFail.stop(); g.pool.Close() }

// Handler returns the HTTP routes of the gateway.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /v1/models", g.models)
	mux.HandleFunc("GET /v1/models/{model}/capabilities", g.capabilities)
	mux.HandleFunc("GET /v1/status", g.status)
	mux.HandleFunc("POST /v1/import-leases", g.createImportLease)
	mux.HandleFunc("PUT /v1/import-leases/{id}", g.renewImportLease)
	mux.HandleFunc("DELETE /v1/import-leases/{id}", g.releaseImportLease)
	mux.Handle("GET /admin/metrics", g.Admin(g.MetricsHandler()))
	ui := webui.Handler()
	mux.Handle("/{$}", ollamaRoot(ui))
	for _, path := range []string{"/app.js", "/style.css", "/model-profile"} {
		mux.Handle(path, ui)
	}
	mux.Handle("GET /ui/", ui)
	mux.HandleFunc("POST /v1/chat/completions", g.track(g.chat))
	mux.HandleFunc("POST /v1/messages", g.track(g.messages))
	mux.HandleFunc("POST /v1/messages/count_tokens", g.countTokens)
	mux.HandleFunc("POST /v1/completions", g.track(g.completions))
	mux.HandleFunc("POST /v1/embeddings", g.track(g.embeddings))
	g.ollamaRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		apiError(w, 404, "not_found", "Endpunkt wird nicht unterstützt")
	})
	return mux
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func apiError(w http.ResponseWriter, status int, code, message string) {
	setErrorCode(w, code)
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": message, "type": "gateway_error", "param": nil, "code": code}})
}

// paramWriter answers in the OpenAI error shape with the offending field as param.
func paramWriter(param string) errorWriter {
	return func(w http.ResponseWriter, status int, code, msg string) {
		var p any
		if param != "" {
			p = param
		}
		setErrorCode(w, code)
		writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg, "type": "gateway_error", "param": p, "code": code}})
	}
}
func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func (g *Gateway) append(e event.Event) error {
	if g.auditFailed.Load() {
		return errors.New("audit unavailable; restart after recovery required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), auditAppendTimeout)
	defer cancel()
	err := g.audit.Append(ctx, e)
	g.recordTerminal(e)
	// Only a real write or integrity failure latches. A timeout (ours or a lock wait) wrote nothing and says
	// nothing about the store: that request fails with 503, the next one may succeed.
	if err != nil && !errors.Is(err, event.ErrTransient) && ctx.Err() == nil {
		g.auditFailed.Store(true)
	}
	return err
}

const (
	auditAppendTimeout  = 5 * time.Second
	statusAuditInterval = time.Minute
)

// errorWriter writes an API error in one wire format (OpenAI or Anthropic).
type errorWriter func(w http.ResponseWriter, status int, code, msg string)

// rejectWith audits a rejected request and then answers it through write. If the audit
// write fails the client gets 503 audit_unavailable instead.
func (g *Gateway) rejectWith(write errorWriter, w http.ResponseWriter, e event.Event, status int, code, msg string) {
	e.Type = "request.rejected"
	e.Status = status
	e.Outcome = code
	if err := g.append(e); err != nil {
		slog.Error("audit write failed", "request_id", e.RequestID, "err", err)
		write(w, 503, "audit_unavailable", "Audit-Speicher nicht verfügbar")
		return
	}
	write(w, status, code, msg)
}
func (g *Gateway) reject(w http.ResponseWriter, e event.Event, status int, code, msg string) {
	g.rejectWith(apiError, w, e, status, code, msg)
}

// identify authenticates the request and fills the audit identity; it answers the client on failure.
func (g *Gateway) identify(w http.ResponseWriter, r *http.Request) (event.Event, bool) {
	e, _, ok := g.identifyKey(w, r)
	return e, ok
}

// identifyKey is identify that also returns the matched key.
func (g *Gateway) identifyKey(w http.ResponseWriter, r *http.Request) (event.Event, apikey.Record, bool) {
	e := event.Event{RequestID: newID()}
	var key apikey.Record
	if g.auditFailed.Load() {
		apiError(w, 503, "audit_unavailable", "Audit-Speicher nicht verfügbar; der Betreiber muss ihn wiederherstellen")
		return e, key, false
	}
	w.Header().Set("X-Request-ID", e.RequestID)
	if ep := endpointLabel(r.URL.Path); ep != "" {
		g.met.endpoints.Store(e.RequestID, ep)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	key, found := g.lookupKey(r)
	if !found {
		g.rejectUnauthenticated(w, r, e)
		return e, key, false
	}
	e.KeyID = key.ID
	e.UserID = key.Owner
	// An empty header means "no sub-user": some clients always send configured headers.
	users := slices.DeleteFunc(r.Header.Values("X-User-ID"), func(v string) bool { return strings.TrimSpace(v) == "" })
	if len(users) > 1 || len(users) == 1 && !config.ValidID(users[0]) {
		g.reject(w, e, 400, "invalid_user_id", "Genau ein X-User-ID erforderlich (1-128 Zeichen: ASCII-Buchstaben, Ziffern, . _ : -)")
		return e, key, false
	}
	if len(users) == 1 {
		e.SubUser = users[0]
	}
	return e, key, true
}

// fixedKey is the context value an in-process listener sets to authenticate requests that carry no key.
type fixedKey struct{}

// WithFixedKey makes requests without an own Bearer key act as the key with this ID. A revoked
// key is rejected like any unknown one. Only trusted in-process listeners may call it.
func WithFixedKey(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, fixedKey{}, id)
}

// lookupKey resolves the presented key; a presented key always wins over the fixed one.
func (g *Gateway) lookupKey(r *http.Request) (apikey.Record, bool) {
	candidate := bearerOrAPIKey(r)
	if candidate != "" {
		return g.keys.Lookup(sha256.Sum256([]byte(candidate)))
	}
	if id, ok := r.Context().Value(fixedKey{}).(string); ok {
		return g.keys.ByID(id)
	}
	return apikey.Record{}, false
}
func (g *Gateway) models(w http.ResponseWriter, r *http.Request) {
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	e.Type = "models.listed"
	e.Status = 200
	if err := g.append(e); err != nil {
		apiError(w, 503, "audit_unavailable", "Audit-Speicher nicht verfügbar")
		return
	}
	data := []map[string]any{}
	for _, m := range g.pool.Models() {
		data = append(data, map[string]any{"id": m, "object": "model", "created": 0, "owned_by": "local"})
	}
	writeJSON(w, 200, map[string]any{"object": "list", "data": data})
}

type chatRequest struct {
	hasImages           bool              // set by validation; never marshalled
	Model               string            `json:"model"`
	Messages            []json.RawMessage `json:"messages"`
	Stream              bool              `json:"stream,omitempty"`
	MaxTokens           *int              `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int              `json:"max_completion_tokens,omitempty"`
	Temperature         *float64          `json:"temperature,omitempty"`
	TopP                *float64          `json:"top_p,omitempty"`
	Stop                json.RawMessage   `json:"stop,omitempty"`
	Seed                *int64            `json:"seed,omitempty"`
	FrequencyPenalty    *float64          `json:"frequency_penalty,omitempty"`
	PresencePenalty     *float64          `json:"presence_penalty,omitempty"`
	StreamOptions       *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	ChatTemplate *struct {
		EnableThinking *bool `json:"enable_thinking,omitempty"`
	} `json:"chat_template_kwargs,omitempty"`
	User string `json:"user,omitempty"`
	N    *int   `json:"n,omitempty"`
	// Engine-specific sampling and format fields llama-server understands (see fields.go).
	MinP                 *float64        `json:"min_p,omitempty"`
	TopK                 *int            `json:"top_k,omitempty"`
	RepeatPenalty        *float64        `json:"repeat_penalty,omitempty"`
	LogitBias            json.RawMessage `json:"logit_bias,omitempty"`
	ResponseFormat       json.RawMessage `json:"response_format,omitempty"`
	ContinueFinalMessage *bool           `json:"continue_final_message,omitempty"`
	AddGenerationPrompt  *bool           `json:"add_generation_prompt,omitempty"`
	// Tool calling: validated in tools.go and forwarded unchanged.
	Tools             json.RawMessage `json:"tools,omitempty"`
	ToolChoice        json.RawMessage `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
}

// validateSampling checks the output limit and sampling parameters, filling in the default output limit.
func validateSampling(v *chatRequest, c config.Config) error {
	if v.N != nil && *v.N != 1 {
		return badField("n")
	}
	if v.MaxTokens != nil && v.MaxCompletionTokens != nil {
		return badField("max_tokens")
	}
	limit := v.MaxTokens
	if v.MaxCompletionTokens != nil {
		limit = v.MaxCompletionTokens
	}
	if limit != nil && (*limit < 1 || *limit > c.MaxOutputTokens) {
		return badField("max_tokens")
	}
	if limit == nil {
		x := c.MaxOutputTokens
		v.MaxTokens = &x
	}
	if err := validSamplingRanges(v); err != nil {
		return err
	}
	return validateExtras(v)
}

// validSamplingRanges checks temperature, top_p, penalties and stop sequences.
func validSamplingRanges(v *chatRequest) error {
	if v.Temperature != nil && (*v.Temperature < 0 || *v.Temperature > 2) {
		return badField("temperature")
	}
	if v.TopP != nil && (*v.TopP < 0 || *v.TopP > 1) {
		return badField("top_p")
	}
	if p := v.FrequencyPenalty; p != nil && (*p < -2 || *p > 2) {
		return badField("frequency_penalty")
	}
	if p := v.PresencePenalty; p != nil && (*p < -2 || *p > 2) {
		return badField("presence_penalty")
	}
	if len(v.Stop) > 0 {
		var one string
		var many []string
		if json.Unmarshal(v.Stop, &one) != nil {
			if json.Unmarshal(v.Stop, &many) != nil || len(many) > 4 {
				return badField("stop")
			}
		}
	}
	return nil
}

func decodeRequest(w http.ResponseWriter, r *http.Request, c config.Config) (v chatRequest, ignored []string, err error) {
	if v, ignored, err = parseChatBody(w, r, c); err != nil {
		return v, nil, err
	}
	if !config.ValidID(v.Model) {
		return v, nil, &fieldError{param: "model", msg: "Feld fehlt oder ist ungültig"}
	}
	if len(v.Messages) == 0 || len(v.Messages) > 1024 {
		return v, nil, &fieldError{param: "messages", msg: "Erwartet 1 bis 1024 Nachrichten"}
	}
	for i, raw := range v.Messages {
		if err := validateChatMessage(raw, &v.hasImages); err != nil {
			return v, nil, scopeField(err, fmt.Sprintf("messages[%d]", i))
		}
	}
	if len(v.Tools) > 0 {
		if err := validateTools(v.Tools); err != nil {
			return v, nil, err
		}
	}
	if len(v.ToolChoice) > 0 {
		if err := validateToolChoice(v.ToolChoice); err != nil {
			return v, nil, err
		}
	}
	if err := validateSampling(&v, c); err != nil {
		return v, nil, err
	}
	return v, ignored, nil
}

// maxListedModels bounds the model hint of a model_not_found answer.
const maxListedModels = 10

// unknownModelMsg names the ready models; callers are authenticated before they get here.
func (g *Gateway) unknownModelMsg() string {
	names := g.pool.Models()
	slices.Sort(names)
	if len(names) == 0 {
		return "Unbekanntes Modell; derzeit ist kein Modell bereit"
	}
	more := ""
	if len(names) > maxListedModels {
		more, names = fmt.Sprintf(" (+%d weitere)", len(names)-maxListedModels), names[:maxListedModels]
	}
	return "Unbekanntes Modell; bereit: " + strings.Join(names, ", ") + more
}

func (g *Gateway) chat(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	if !g.requireJSON(w, r, e) {
		return
	}
	v, ignored, err := decodeRequest(w, r, g.cfg)
	if err != nil {
		status := 400
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = 413
		}
		param, msg := paramOf(err)
		g.rejectWith(paramWriter(param), w, e, status, "invalid_request", msg)
		return
	}
	e.Model = v.Model
	e.IgnoredFields = strings.Join(ignored, ",")
	if !g.checkUser(w, e, v.User) || !g.checkModel(w, e, v.Model, false) {
		return
	}
	if v.hasImages && !g.checkVision(w, e, v.Model, false) {
		return
	}
	// Do not disclose the customer identity to the inference engine.
	v.User = ""
	model := v.Model
	g.forward(w, r, e, start, model, v.Stream, v.hasImages, func(upstream string) []byte {
		v.Model = upstream
		if v.Stream {
			v.StreamOptions = &struct {
				IncludeUsage bool `json:"include_usage"`
			}{IncludeUsage: true}
		}
		body, _ := marshalRaw(v)
		return body
	}, g.chatDialect())
}

// marshalRaw is json.Marshal without HTML escaping: json.Marshal turns <, > and & into \u00XX
// escapes, which inflates code-heavy request bodies and thus the upstream prompt size.
func marshalRaw(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
func normalize(data []byte, model string, e *event.Event) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return nil, errors.New("invalid chunk")
	}
	if _, ok := obj["error"]; ok {
		return nil, errors.New("upstream error")
	}
	var choices []json.RawMessage
	if raw, ok := obj["choices"]; !ok || json.Unmarshal(raw, &choices) != nil {
		return nil, errors.New("choices missing")
	}
	if raw, ok := obj["usage"]; ok && string(raw) != "null" {
		var u struct {
			Prompt     *int64 `json:"prompt_tokens"`
			Completion *int64 `json:"completion_tokens"`
		}
		if json.Unmarshal(raw, &u) == nil {
			e.PromptTokens = u.Prompt
			e.CompletionTokens = u.Completion
		}
	}
	obj["model"], _ = json.Marshal(model)
	return json.Marshal(obj)
}
func (g *Gateway) status(w http.ResponseWriter, r *http.Request) {
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	if g.statusDue(e.KeyID) {
		e.Type = "status.viewed"
		e.Status = 200
		if err := g.append(e); err != nil {
			apiError(w, 503, "audit_unavailable", "Audit-Speicher nicht verfügbar")
			return
		}
	}
	writeJSON(w, 200, map[string]any{"nodes": g.pool.Snapshot(), "models": g.pool.Models()})
}

// statusDue reports whether a status read of key is audited: dashboards poll every few
// seconds, so only the first read per key and minute is recorded.
func (g *Gateway) statusDue(key string) bool {
	now := g.now()
	if last, ok := g.statusSeen.Load(key); ok && now.Sub(last.(time.Time)) < statusAuditInterval {
		return false
	}
	g.statusSeen.Store(key, now)
	return true
}

// Admin separates management privileges from ordinary inference API credentials.
func (g *Gateway) Admin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e, key, ok := g.identifyKey(w, r)
		if !ok {
			return
		}
		if !key.Admin {
			g.reject(w, e, 403, "admin_required", "Administrator-Schlüssel erforderlich")
			return
		}
		// Bearer headers are never attached automatically by browsers. Reject cross-site mutations too.
		if r.Method != "GET" && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			g.reject(w, e, 403, "cross_site_request", "Anfrage muss vom selben Ursprung stammen")
			return
		}
		e.Actor = "admin:" + e.UserID
		next.ServeHTTP(w, r.WithContext(event.WithContext(r.Context(), e)))
	})
}
