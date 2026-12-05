package gateway

// POST /v1/embeddings (OpenAI): vectors from an embedding model, with auth, fair queue and metadata-only audit.

import (
	"encoding/json"
	"errors"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"net/http"
	"strings"
	"time"
)

const maxEmbeddingInputs = 256

type embeddingRequest struct {
	Model          string          `json:"model"`
	Input          json.RawMessage `json:"input"`
	EncodingFormat string          `json:"encoding_format,omitempty"`
	User           string          `json:"user,omitempty"`
}

func decodeEmbedding(w http.ResponseWriter, r *http.Request, c config.Config) (v embeddingRequest, ignored []string, err error) {
	body, ignored, err := readJSONObject(w, r, c, jsonFields[embeddingRequest]())
	if err != nil {
		return v, nil, err
	}
	if err = decodeInto(body, &v); err != nil {
		return v, nil, err
	}
	if !config.ValidID(v.Model) {
		return v, nil, badField("model")
	}
	if err = validTextList(v.Input, "input", maxEmbeddingInputs); err != nil {
		return v, nil, err
	}
	// base64 is not offered: the engine's support differs between builds.
	if v.EncodingFormat != "" && v.EncodingFormat != "float" {
		return v, nil, badField("encoding_format")
	}
	return v, ignored, nil
}

func (g *Gateway) embeddings(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	if ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]; ct != "application/json" {
		g.reject(w, e, 415, "invalid_content_type", "Content-Type application/json required")
		return
	}
	v, ignored, err := decodeEmbedding(w, r, g.cfg)
	if err != nil {
		g.rejectBody(w, e, err)
		return
	}
	e.Model = v.Model
	e.IgnoredFields = strings.Join(ignored, ",")
	if !g.checkUser(w, e, v.User) || !g.checkModel(w, e, v.Model) {
		return
	}
	v.User = ""
	d := g.chatDialect()
	d.path, d.normalize = pathEmbeddings, normalizeEmbeddings
	model := v.Model
	g.forward(w, r, e, start, model, false, func(upstream string) []byte {
		v.Model = upstream
		body, _ := marshalRaw(v)
		return body
	}, d)
}

// normalizeEmbeddings checks the engine answer, records the token usage and restores the public model name.
func normalizeEmbeddings(data []byte, model string, e *event.Event) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return nil, errors.New("invalid embeddings")
	}
	var items []struct {
		Embedding []float64 `json:"embedding"`
	}
	if json.Unmarshal(obj["data"], &items) != nil || len(items) == 0 {
		return nil, errors.New("data missing")
	}
	for _, it := range items {
		if len(it.Embedding) == 0 {
			return nil, errors.New("empty embedding")
		}
	}
	var u struct {
		Prompt *int64 `json:"prompt_tokens"`
	}
	if json.Unmarshal(obj["usage"], &u) == nil {
		e.PromptTokens = u.Prompt
	}
	obj["model"], _ = json.Marshal(model)
	return json.Marshal(obj)
}
