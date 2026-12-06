package agent

import (
	"context"
	"localaiserver/internal/management"
	"net/http"
	"testing"
	"time"
)

// classify is the single-shot form: the code for a complete output text.
func classify(output string) (string, bool) {
	d := newDiagnostics()
	d.Write([]byte(output))
	return d.result()
}

func withDetect(f func() Hardware) Option { return func(m *ModelManager) { m.detect = f } }

func withClient(c *http.Client) Option    { return func(m *ModelManager) { m.client = c } }
func withPolicy(f func(p *policy)) Option { return func(m *ModelManager) { f(&m.policy) } }

// collectProps polls /props of the configured engine until it answers.
func (m *ModelManager) collectProps(ctx context.Context, gen, planGPU string) {
	m.collectInstanceProps(ctx, gen, planGPU, m.engine, nil, 0)
}

// waitFor polls cond until it holds or a 10 second deadline passes.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached before deadline")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// overlayAfterProbe is overlay once the first, asynchronous look at the file has finished.
func overlayAfterProbe(l *localFile, path string, r *management.Report) {
	l.probe(path)
	for {
		if _, _, known := l.probe(path); known {
			break
		}
		time.Sleep(time.Millisecond)
	}
	l.overlay(path, r)
}
