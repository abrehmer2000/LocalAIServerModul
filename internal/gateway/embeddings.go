package gateway

// POST /v1/embeddings (OpenAI): vectors from an embedding model, with auth, fair queue and metadata-only audit.

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"math"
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
	if len(ignored) > 0 { // embeddings stay strict: a dropped field such as dimensions would change the result
		return v, nil, &fieldError{param: ignored[0], msg: "Unbekanntes Feld"}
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
	if v.EncodingFormat != "" && v.EncodingFormat != "float" && v.EncodingFormat != "base64" {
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
	if !g.requireJSON(w, r, e) {
		return
	}
	v, ignored, err := decodeEmbedding(w, r, g.cfg)
	if err != nil {
		g.rejectBody(w, e, err)
		return
	}
	e.Model = v.Model
	e.IgnoredFields = strings.Join(ignored, ",")
	if !g.checkUser(w, e, v.User) || !g.checkModel(w, e, v.Model, true) {
		return
	}
	v.User = ""
	d := g.chatDialect()
	d.path = pathEmbeddings
	// The engine always answers floats; base64 is produced here because the OpenAI SDKs request it by default.
	base64Out := v.EncodingFormat == "base64"
	v.EncodingFormat = "float"
	d.normalize = func(data []byte, model string, e *event.Event) ([]byte, error) {
		return normalizeEmbeddings(data, model, e, base64Out)
	}
	model := v.Model
	g.forward(w, r, e, start, model, false, false, func(upstream string) []byte {
		v.Model = upstream
		body, _ := marshalRaw(v)
		return body
	}, d)
}

// normalizeEmbeddings checks the engine answer, records the token usage and restores the public model name.
func normalizeEmbeddings(data []byte, model string, e *event.Event, base64Out bool) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return nil, errors.New("invalid embeddings")
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(obj["data"], &items) != nil || len(items) == 0 {
		return nil, errors.New("data missing")
	}
	for _, it := range items {
		var vec []float32
		if json.Unmarshal(it["embedding"], &vec) != nil || len(vec) == 0 {
			return nil, errors.New("empty embedding")
		}
		if base64Out {
			it["embedding"], _ = json.Marshal(encodeFloat32LE(vec))
		}
	}
	obj["data"], _ = json.Marshal(items)
	var u struct {
		Prompt *int64 `json:"prompt_tokens"`
	}
	if json.Unmarshal(obj["usage"], &u) == nil {
		e.PromptTokens = u.Prompt
	}
	obj["model"], _ = json.Marshal(model)
	return json.Marshal(obj)
}

// encodeFloat32LE packs vec as little-endian float32 in Base64, the OpenAI base64 embedding format.
func encodeFloat32LE(vec []float32) string {
	buf := make([]byte, 4*len(vec))
	for i, f := range vec {
		binary.LittleEndian.PutUint32(buf[4*i:], math.Float32bits(f))
	}
	return base64.StdEncoding.EncodeToString(buf)
}
