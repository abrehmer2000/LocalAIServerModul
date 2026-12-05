package gateway

// Request-field tolerance for /v1/chat/completions: which fields are forwarded, which are
// dropped with an audit note, and how a rejected field is named to the client.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/config"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const (
	maxLogitBias = 300
	maxTopK      = 10000
)

var paramNameRE = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]{1,64}$`)

// auditFieldName makes a client-supplied field name safe for the audit log (names only, never values).
func auditFieldName(k string) string {
	if config.ValidID(k) {
		return k
	}
	return "invalid_name"
}

const maxIgnoredNames = 16

// capIgnored keeps the audit line short when a client sends many unknown fields: the first names, then "+N".
func capIgnored(names []string) []string {
	if len(names) <= maxIgnoredNames {
		return names
	}
	return append(names[:maxIgnoredNames:maxIgnoredNames], fmt.Sprintf("+%d", len(names)-maxIgnoredNames))
}

// fieldError names the offending request field; the name goes to the client as `param`.
type fieldError struct {
	param string
	msg   string
}

func (e *fieldError) Error() string { return e.msg + ": " + e.param }

func badField(param string) error {
	return &fieldError{param: param, msg: "Ungültiger Wert für Feld"}
}

// paramOf returns a client-safe field name from err, or "" when err names none.
func paramOf(err error) (param, msg string) {
	var fe *fieldError
	if errors.As(err, &fe) && fe.param == "" {
		return "", fe.msg
	}
	if errors.As(err, &fe) && paramNameRE.MatchString(fe.param) {
		return fe.param, fe.msg + ": " + fe.param
	}
	var se *json.SyntaxError
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return "", "Anfrage zu groß"
	case errors.As(err, &se):
		return "", fmt.Sprintf("JSON nicht lesbar (Byte %d)", se.Offset)
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "", "JSON nicht lesbar (Eingabe endet unerwartet)"
	}
	return "", genericInvalid
}

// scopeField prefixes the param of a fieldError with its enclosing path.
func scopeField(err error, prefix string) error {
	var fe *fieldError
	if errors.As(err, &fe) && strings.HasPrefix(fe.param, "content[") {
		return &fieldError{param: prefix + "." + fe.param, msg: fe.msg}
	}
	return err
}

// jsonSyntaxError describes where body stops being JSON, without echoing any of it.
func jsonSyntaxError(body []byte, err error) error {
	var se *json.SyntaxError
	off := int64(len(body))
	if errors.As(err, &se) {
		off = min(se.Offset, off)
	}
	line := 1 + bytes.Count(body[:off], []byte("\n"))
	col := int(off) - bytes.LastIndexByte(body[:off], '\n')
	return &fieldError{msg: fmt.Sprintf("JSON nicht lesbar (Zeile %d, Spalte %d)", line, col)}
}

// chatJSONFields lists the JSON names of the chatRequest struct.
func chatJSONFields() []string {
	t := reflect.TypeFor[chatRequest]()
	var out []string
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			out = append(out, name)
		}
	}
	return out
}

// parseChatBody reads the bounded body, drops unknown top-level fields (OpenAI SDKs send many) and decodes the rest.
// ignored lists the dropped fields (names only, never values).
func parseChatBody(w http.ResponseWriter, r *http.Request, c config.Config) (v chatRequest, ignored []string, err error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, c.MaxBodyBytes))
	if err != nil {
		return v, nil, err
	}
	var top map[string]json.RawMessage
	d := json.NewDecoder(bytes.NewReader(body))
	if err = d.Decode(&top); err != nil {
		return v, nil, jsonSyntaxError(body, err)
	}
	if top == nil {
		return v, nil, &fieldError{msg: "JSON-Objekt erwartet"}
	}
	if d.Decode(new(any)) != io.EOF {
		return v, nil, &fieldError{msg: "Nach dem JSON-Objekt folgen weitere Daten"}
	}
	known := chatJSONFields()
	for k := range top {
		if !slices.Contains(known, k) {
			ignored = append(ignored, auditFieldName(k))
		}
	}
	slices.Sort(ignored)
	ignored = capIgnored(ignored)
	if err = json.Unmarshal(body, &v); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			return v, nil, badField(te.Field)
		}
		return v, nil, err
	}
	return v, ignored, nil
}

// validateExtras checks the sampling and format fields that are forwarded to llama-server.
func validateExtras(v *chatRequest) error {
	if v.MinP != nil && (*v.MinP < 0 || *v.MinP > 1) {
		return badField("min_p")
	}
	if v.TopK != nil && (*v.TopK < 0 || *v.TopK > maxTopK) {
		return badField("top_k")
	}
	if v.RepeatPenalty != nil && (*v.RepeatPenalty <= 0 || *v.RepeatPenalty > 4) {
		return badField("repeat_penalty")
	}
	if v.ContinueFinalMessage != nil && *v.ContinueFinalMessage && v.AddGenerationPrompt == nil {
		f := false // llama.cpp refuses both flags true; continuing implies no new turn
		v.AddGenerationPrompt = &f
	}
	if len(v.LogitBias) > 0 {
		if err := validLogitBias(v.LogitBias); err != nil {
			return err
		}
	}
	if len(v.ResponseFormat) > 0 {
		return normalizeResponseFormat(v)
	}
	return nil
}

// validLogitBias accepts the OpenAI shape {"<token id>": -100..100}.
func validLogitBias(raw json.RawMessage) error {
	var m map[string]float64
	if json.Unmarshal(raw, &m) != nil || len(m) > maxLogitBias {
		return badField("logit_bias")
	}
	for k, x := range m {
		if k == "" || strings.Trim(k, "0123456789") != "" || len(k) > 9 || x < -100 || x > 100 {
			return badField("logit_bias")
		}
	}
	return nil
}

// normalizeResponseFormat keeps only type and json_schema; "text" is the default and is dropped.
func normalizeResponseFormat(v *chatRequest) error {
	var rf struct {
		Type       string          `json:"type"`
		JSONSchema json.RawMessage `json:"json_schema"`
	}
	if json.Unmarshal(v.ResponseFormat, &rf) != nil {
		return badField("response_format")
	}
	switch rf.Type {
	case "text":
		v.ResponseFormat = nil
	case "json_object":
		v.ResponseFormat = json.RawMessage(`{"type":"json_object"}`)
	case "json_schema":
		var js struct {
			Schema map[string]json.RawMessage `json:"schema"`
		}
		if json.Unmarshal(rf.JSONSchema, &js) != nil || js.Schema == nil {
			return badField("response_format.json_schema")
		}
		v.ResponseFormat, _ = marshalRaw(map[string]any{"type": rf.Type, "json_schema": rf.JSONSchema})
	default:
		return badField("response_format.type")
	}
	return nil
}
