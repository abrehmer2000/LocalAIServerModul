package gateway

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/pool"
)

const (
	tinyPNG   = "iVBORw0KGgo="
	chatImage = `{"model":"chat","messages":[{"role":"user","content":[{"type":"text","text":"a"},` +
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,` + tinyPNG + `"}}]}]}`
	msgImage = `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[{"type":"image","source":` +
		`{"type":"base64","media_type":"image/png","data":"` + tinyPNG + `"}}]}]}`
)

// visionSetup serves model "chat" from one dynamic node that reports vision.
func visionSetup(t *testing.T) (string, func() map[string]json.RawMessage) {
	t.Helper()
	h, last := messagesEngine()
	return visionSetupWith(t, h), last
}

// visionSetupWith serves model "chat" from one dynamic vision node backed by engine h.
func visionSetupWith(t *testing.T, h http.Handler) string {
	t.Helper()
	url, _ := visionGateway(t, h)
	return url
}

func visionGateway(t *testing.T, h http.Handler) (string, *Gateway) {
	t.Helper()
	up := httptest.NewServer(h)
	t.Cleanup(up.Close)
	static := config.Node{ID: "s", URL: "http://127.0.0.1:1", Model: "other", UpstreamModel: "o", Revision: "r", Capacity: 1}
	g, err := New(cfg(static), &memoryAudit{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	n := config.Node{ID: "v", URL: up.URL, Model: "chat", UpstreamModel: "engine-model", Revision: "r", Capacity: 1}
	if err = g.pool.AddDynamic(n, &tls.Config{MinVersion: tls.VersionTLS12}, func() pool.Auth { return pool.AuthYes }); err != nil {
		t.Fatal(err)
	}
	g.pool.Heartbeat("v", true, time.Minute)
	g.pool.SetVision("v", true)
	s := httptest.NewServer(g.Handler())
	t.Cleanup(s.Close)
	return s.URL, g
}

func TestImagesRejectedWithoutVision(t *testing.T) {
	url, _ := setup(t, nil) // static node: no vision
	for path, body := range map[string]string{"/v1/chat/completions": chatImage, "/v1/messages": msgImage} {
		code, out := post(t, url, path, body)
		if code != 400 || !strings.Contains(out, "keine Bilder") {
			t.Errorf("%s: %d %s", path, code, out)
		}
	}
	if _, out := post(t, url, "/v1/chat/completions", chatImage); !strings.Contains(out, "model_has_no_vision") {
		t.Errorf("code missing: %s", out)
	}
}

func TestImagesRejectedByURL(t *testing.T) {
	url, _ := visionSetup(t)
	chatURL := strings.Replace(chatImage, "data:image/png;base64,"+tinyPNG, "https://example.org/a.png", 1)
	msgURL := strings.Replace(msgImage, `{"type":"base64","media_type":"image/png","data":"`+tinyPNG+`"}`,
		`{"type":"url","url":"https://example.org/a.png"}`, 1)
	for path, body := range map[string]string{"/v1/chat/completions": chatURL, "/v1/messages": msgURL} {
		if code, out := post(t, url, path, body); code != 400 || strings.Contains(out, "model_has_no_vision") {
			t.Errorf("%s: %d %s", path, code, out)
		}
	}
}

func TestImagesForwardedWithVision(t *testing.T) {
	url, last := visionSetup(t)
	if code, out := post(t, url, "/v1/messages", msgImage); code != 200 {
		t.Fatal(code, out)
	}
	// Anthropic blocks go to the engine's /v1/messages, which turns the base64 source into an image_url itself.
	if body := string(last()["messages"]); !strings.Contains(body, `"source":{"type":"base64","media_type":"image/png"`) ||
		!strings.Contains(body, tinyPNG) {
		t.Fatalf("image block lost: %s", body)
	}
}

func TestChatImagesForwardedWithVision(t *testing.T) {
	var got string
	url := visionSetupWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"c","object":"chat.completion","model":"engine-model","choices":[{"index":0,`+
			`"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	if code, out := post(t, url, "/v1/chat/completions", chatImage); code != 200 {
		t.Fatal(code, out)
	}
	if !strings.Contains(got, "data:image/png;base64,"+tinyPNG) {
		t.Fatalf("image part lost: %s", got)
	}
}

func TestImagesUnavailableWhileVisionNodeRestarts(t *testing.T) {
	url, g := visionGateway(t, http.NotFoundHandler())
	g.pool.Heartbeat("v", false, time.Minute) // the engine restarts; the vision capability is remembered
	for path, body := range map[string]string{"/v1/chat/completions": chatImage, "/v1/messages": msgImage} {
		code, out := post(t, url, path, body)
		if code != 503 || strings.Contains(out, "model_has_no_vision") {
			t.Errorf("%s: %d %s", path, code, out)
		}
	}
	g.pool.SetVision("v", false)
	if code, out := post(t, url, "/v1/chat/completions", chatImage); code != 400 || !strings.Contains(out, "model_has_no_vision") {
		t.Errorf("without vision: %d %s", code, out)
	}
}
