package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

var toolNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func isJSONObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	var m map[string]json.RawMessage
	return len(t) > 0 && t[0] == '{' && json.Unmarshal(t, &m) == nil && m != nil
}
func isNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || string(t) == "null"
}

// validateTextContent accepts a JSON string or an array of {type:"text",text} parts; with images non-nil it also
// accepts image_url parts and sets *images.
func validateTextContent(raw json.RawMessage, images *bool) error {
	t := bytes.TrimSpace(raw)
	if len(t) > 0 && t[0] == '"' {
		var s string
		return json.Unmarshal(t, &s)
	}
	var parts []json.RawMessage
	if json.Unmarshal(t, &parts) != nil {
		return errors.New("content must be string or array of text parts")
	}
	for j, p := range parts {
		var part struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		// the type is read first: image parts carry fields the strict decode below rejects
		_ = json.Unmarshal(p, &part)
		if part.Type == "image_url" || part.Type == "image" {
			param := fmt.Sprintf("content[%d]", j)
			if images == nil || part.Type == "image" {
				return &fieldError{param: param, msg: "Bilder sind hier nicht erlaubt"}
			}
			if err := validImagePart(p); err != nil {
				return &fieldError{param: param, msg: err.Error()}
			}
			*images = true
			continue
		}
		d := json.NewDecoder(bytes.NewReader(p))
		d.DisallowUnknownFields()
		if d.Decode(&part) != nil {
			return errors.New("invalid content part")
		}
		if part.Type != "text" {
			return errors.New("only text content parts supported")
		}
	}
	return nil
}

// validateChatMessage checks one OpenAI chat message including tool roles.
func validateChatMessage(raw json.RawMessage, images *bool) error {
	var m struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		Name       string          `json:"name,omitempty"`
		ToolCallID string          `json:"tool_call_id,omitempty"`
		ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return errors.New("unsupported message shape")
	}
	switch m.Role {
	case "system", "user", "developer":
		if m.ToolCallID != "" || len(m.ToolCalls) > 0 || isNull(m.Content) {
			return errors.New("invalid message")
		}
	case "tool":
		if m.ToolCallID == "" || len(m.ToolCallID) > 256 || len(m.ToolCalls) > 0 {
			return errors.New("tool message needs tool_call_id")
		}
		if isNull(m.Content) {
			return errors.New("tool content required")
		}
		return validateTextContent(m.Content, nil)
	case "assistant":
		if m.ToolCallID != "" {
			return errors.New("invalid assistant message")
		}
		if len(m.ToolCalls) > 0 {
			if err := validateToolCalls(m.ToolCalls); err != nil {
				return err
			}
			if isNull(m.Content) {
				return nil
			}
		} else if isNull(m.Content) {
			return errors.New("content required")
		}
	default:
		return errors.New("unsupported message role")
	}
	if m.Role != "user" {
		images = nil
	}
	return validateTextContent(m.Content, images)
}

func validateToolCalls(raw json.RawMessage) error {
	var calls []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&calls) != nil || len(calls) > 128 {
		return errors.New("invalid tool_calls")
	}
	for _, c := range calls {
		if c.ID == "" || len(c.ID) > 256 || c.Type != "function" || !toolNameRE.MatchString(c.Function.Name) {
			return errors.New("invalid tool call")
		}
	}
	return nil
}

func validateTools(raw json.RawMessage) error {
	var tools []json.RawMessage
	if json.Unmarshal(raw, &tools) != nil || len(tools) > 128 {
		return errors.New("tools must be an array of at most 128 entries")
	}
	for _, t := range tools {
		var tool struct {
			Type     string `json:"type"`
			Function struct {
				Name        string          `json:"name"`
				Description string          `json:"description,omitempty"`
				Parameters  json.RawMessage `json:"parameters,omitempty"`
				Strict      *bool           `json:"strict,omitempty"`
			} `json:"function"`
		}
		d := json.NewDecoder(bytes.NewReader(t))
		d.DisallowUnknownFields()
		if d.Decode(&tool) != nil || tool.Type != "function" || !toolNameRE.MatchString(tool.Function.Name) {
			return errors.New("invalid tool definition")
		}
		if len(tool.Function.Parameters) > 0 && !isJSONObject(tool.Function.Parameters) {
			return errors.New("tool parameters must be an object")
		}
	}
	return nil
}

func validateToolChoice(raw json.RawMessage) error {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "auto" || s == "none" || s == "required" {
			return nil
		}
		return errors.New("invalid tool_choice")
	}
	var o struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&o) != nil || o.Type != "function" || !toolNameRE.MatchString(o.Function.Name) {
		return errors.New("invalid tool_choice")
	}
	return nil
}
