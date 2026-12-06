package gateway

// Ollama's empty generate/chat request (load or, with keep_alive 0, unload a model) as an internal call: it goes
// through the normal node selection to the agent's load endpoint and runs no inference.

import (
	"net/http"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

type loadRequest struct {
	Model string `json:"model"`
}

// loadModel is called with the body {"model": ...}; the ollamaWriter turns the answer into done_reason load/unload.
func (g *Gateway) loadModel(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	e, ok := g.identify(w, r)
	if !ok {
		return
	}
	if !g.requireJSON(w, r, e) {
		return
	}
	body, _, err := readJSONObject(w, r, g.cfg, jsonFields[loadRequest]())
	var v loadRequest
	if err == nil {
		err = decodeInto(body, &v)
	}
	if err == nil && !config.ValidID(v.Model) {
		err = badField("model")
	}
	if err != nil {
		g.rejectBody(w, e, err)
		return
	}
	e.Model = v.Model
	if !g.checkModel(w, e, v.Model, false) {
		return
	}
	d := g.chatDialect()
	d.path = management.LoadPath
	var answer []byte
	d.loadOutcome = func() string {
		outcome := unloadOutcome(answer)
		if ow, ok := w.(*ollamaWriter); ok && outcome != "forwarded" { // older agents give no result to report
			ow.unload = outcome
		}
		return outcome
	}
	d.normalize = func(data []byte, _ string, _ *event.Event) ([]byte, error) {
		answer = data
		return []byte(`{"choices":[{"message":{"role":"assistant","content":""}}]}`), nil
	}
	g.forward(w, r, e, start, v.Model, false, false, func(upstream string) []byte {
		b, _ := marshalRaw(loadRequest{Model: upstream})
		return b
	}, d)
}
