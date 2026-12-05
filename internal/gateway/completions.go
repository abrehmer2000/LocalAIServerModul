package gateway

// POST /v1/completions: the legacy text-completion API for batch tools, with the chat guarantees.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"
)

const (
	maxPromptEntries = 16
	pathCompletions  = "/v1/completions"
	pathEmbeddings   = "/v1/embeddings"
)

type completionRequest struct {
	Model            string          `json:"model"`
	Prompt           json.RawMessage `json:"prompt"`
	Stream           bool            `json:"stream,omitempty"`
	MaxTokens        *int            `json:"max_tokens,omitempty"`
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"top_p,omitempty"`
	Stop             json.RawMessage `json:"stop,omitempty"`
	Seed             *int64          `json:"seed,omitempty"`
	FrequencyPenalty *float64        `json:"frequency_penalty,omitempty"`
	PresencePenalty  *float64        `json:"presence_penalty,omitempty"`
	StreamOptions    *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	User          string          `json:"user,omitempty"`
	N             *int            `json:"n,omitempty"`
	MinP          *float64        `json:"min_p,omitempty"`
	TopK          *int            `json:"top_k,omitempty"`
	RepeatPenalty *float64        `json:"repeat_penalty,omitempty"`
	LogitBias     json.RawMessage `json:"logit_bias,omitempty"`
}

// jsonFields lists the JSON names of struct type T.
func jsonFields[T any]() []string {
	t := reflect.TypeFor[T]()
	var out []string
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			out = append(out, name)
		}
	}
	return out
}

// readJSONObject reads the size-limited body and rejects non-objects, trailing data and fields outside known.
// Names listed in drop are accepted and returned, never forwarded.
func readJSONObject(w http.ResponseWriter, r *http.Request, c config.Config, known []string) (body []byte, ignored []string, err error) {
	body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, c.MaxBodyBytes))
	if err != nil {
		return nil, nil, err
	}
	var top map[string]json.RawMessage
	d := json.NewDecoder(bytes.NewReader(body))
	if err = d.Decode(&top); err != nil || top == nil {
		return nil, nil, errors.New("object required")
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, nil, errors.New("trailing JSON")
	}
	drop := ignoredChatFields()
	for k := range top {
		switch {
		case slices.Contains(drop, k):
			ignored = append(ignored, k)
		case !slices.Contains(known, k):
			return nil, nil, &fieldError{param: k, msg: "Unbekanntes Feld"}
		}
	}
	slices.Sort(ignored)
	return body, ignored, nil
}

// decodeInto unmarshals body and names the field of a type error.
func decodeInto(body []byte, v any) error {
	err := json.Unmarshal(body, v)
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) && te.Field != "" {
		return badField(te.Field)
	}
	return err
}

// validTextList accepts one non-empty string or up to limit non-empty strings.
func validTextList(raw json.RawMessage, param string, limit int) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		if one == "" {
			return badField(param)
		}
		return nil
	}
	var many []string
	if json.Unmarshal(raw, &many) != nil || len(many) == 0 || len(many) > limit || slices.Contains(many, "") {
		return badField(param)
	}
	return nil
}

func decodeCompletion(w http.ResponseWriter, r *http.Request, c config.Config) (v completionRequest, ignored []string, err error) {
	body, ignored, err := readJSONObject(w, r, c, jsonFields[completionRequest]())
	if err != nil {
		return v, nil, err
	}
	if err = decodeInto(body, &v); err != nil {
		return v, nil, err
	}
	if !config.ValidID(v.Model) {
		return v, nil, badField("model")
	}
	if err = validTextList(v.Prompt, "prompt", maxPromptEntries); err != nil {
		return v, nil, err
	}
	// The chat validators own the sampling ranges, so the limits stay defined once.
	cv := chatRequest{
		MaxTokens: v.MaxTokens, Temperature: v.Temperature, TopP: v.TopP, Stop: v.Stop, FrequencyPenalty: v.FrequencyPenalty,
		PresencePenalty: v.PresencePenalty, N: v.N, MinP: v.MinP, TopK: v.TopK, RepeatPenalty: v.RepeatPenalty, LogitBias: v.LogitBias,
	}
	if err = validateSampling(&cv, c); err != nil {
		return v, nil, err
	}
	v.MaxTokens = cv.MaxTokens
	return v, ignored, nil
}

func (g *Gateway) completions(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	if ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]; ct != "application/json" {
		g.reject(w, e, 415, "invalid_content_type", "Content-Type application/json required")
		return
	}
	v, ignored, err := decodeCompletion(w, r, g.cfg)
	if err != nil {
		g.rejectBody(w, e, err)
		return
	}
	e.Model = v.Model
	e.IgnoredFields = strings.Join(ignored, ",")
	if !g.checkUser(w, e, v.User) || !g.checkModel(w, e, v.Model) {
		return
	}
	v.User = "" // never disclose the customer identity to the engine
	d := g.chatDialect()
	d.path = pathCompletions
	model := v.Model
	g.forward(w, r, e, start, model, v.Stream, func(upstream string) []byte {
		v.Model = upstream
		if v.Stream {
			v.StreamOptions = &struct {
				IncludeUsage bool `json:"include_usage"`
			}{IncludeUsage: true}
		}
		body, _ := marshalRaw(v)
		return body
	}, d)
}

// rejectBody answers a failed body decode: 413 for oversize bodies, else 400 naming the field.
func (g *Gateway) rejectBody(w http.ResponseWriter, e event.Event, err error) {
	status := 400
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		status = 413
	}
	param, msg := paramOf(err)
	g.rejectWith(paramWriter(param), w, e, status, "invalid_request", msg)
}

// checkUser enforces that a body user matches X-User-ID; it answers the client on mismatch.
func (g *Gateway) checkUser(w http.ResponseWriter, e event.Event, user string) bool {
	if user != "" && e.SubUser != "" && user != e.SubUser {
		g.reject(w, e, 400, "user_mismatch", "Body user must match X-User-ID")
		return false
	}
	return true
}

// checkModel answers 404 for a model no node serves.
func (g *Gateway) checkModel(w http.ResponseWriter, e event.Event, model string) bool {
	if !g.pool.Has(model) {
		g.reject(w, e, 404, "model_not_found", "Unknown model")
		return false
	}
	return true
}
