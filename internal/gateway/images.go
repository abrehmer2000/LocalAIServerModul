package gateway

// Image input: only inline base64 images are accepted, because the central never fetches anything from the network.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"localaiserver/internal/event"
	"localaiserver/internal/pool"
)

const noVisionMsg = "Das Modell kann keine Bilder verarbeiten; ein Modell mit Bildunterstützung (mmproj-Datei) wählen"

var imageTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

// validBase64 checks the encoding without allocating the decoded image.
func validBase64(s string) bool {
	if s == "" {
		return false
	}
	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(s)))
	return err == nil
}

// validImagePart checks an OpenAI {type:"image_url",image_url:{url}} part; url must be a base64 data URI.
func validImagePart(raw json.RawMessage) error {
	var p struct {
		Type     string `json:"type"`
		ImageURL struct {
			URL    string `json:"url"`
			Detail string `json:"detail,omitempty"`
		} `json:"image_url"`
	}
	if err := strictDecode(raw, &p); err != nil {
		return errors.New("invalid image part")
	}
	head, data, ok := strings.Cut(p.ImageURL.URL, ";base64,")
	if !ok || !strings.HasPrefix(head, "data:") || !imageTypes[head[len("data:"):]] || !validBase64(data) {
		return errors.New("eingebettetes Bild (data:image/png|jpeg|webp|gif;base64,…) erforderlich; die Zentrale lädt keine URLs")
	}
	return nil
}

// validAnthropicImage checks an Anthropic image block's source; engines translate base64 sources themselves.
func validAnthropicImage(b map[string]json.RawMessage) error {
	var s struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	}
	if strictDecode(b["source"], &s) != nil || s.Type != "base64" || !imageTypes[s.MediaType] || !validBase64(s.Data) {
		return errors.New("image block needs a base64 source (png, jpeg, webp, gif); url sources are not supported")
	}
	return nil
}

// hasImageBlock reports whether an Anthropic content value holds an image block.
func hasImageBlock(content json.RawMessage) bool {
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		if b.Type == "image" {
			return true
		}
	}
	return false
}

// checkVision answers 400 model_has_no_vision unless a ready node of model reported image support;
// 503 instead if such a node exists but is currently not ready (restart), so batch clients retry.
func (g *Gateway) checkVision(w http.ResponseWriter, e event.Event, model string, anthropic bool) bool {
	if g.pool.HasVision(model) {
		return true
	}
	if g.pool.KnowsVision(model) {
		write := apiError
		if anthropic {
			write = anthropicCodeless
		}
		g.rejectAcquire(w, e, dialect{writeErr: write}, pool.ErrUnavailable)
		return false
	}
	if anthropic {
		g.rejectA(w, e, 400, "model_has_no_vision", noVisionMsg)
	} else {
		g.reject(w, e, 400, "model_has_no_vision", noVisionMsg)
	}
	return false
}
