package agent

import (
	"strings"
	"sync"

	"localaiserver/internal/management"
)

// diagRule maps a lower-cased engine output fragment to a report error code. Rules are checked in
// table order for every line; the first rule that matched anywhere in the output (lowest index) wins,
// so the root cause ranks above the generic "failed to load model" that usually follows it.
type diagRule struct {
	fragment      string
	code          string
	deterministic bool // restarting cannot help; stop after the first occurrence
}

var diagRules = []diagRule{
	{"unknown argument", management.ErrEngineTooOld, true},
	// llama.cpp prints "error: invalid argument: --flag"; a bare "invalid argument" also matches CUDA runtime errors.
	{"error: invalid argument: -", management.ErrEngineTooOld, true},
	{"unrecognized option", management.ErrEngineTooOld, true},
	{"unknown option", management.ErrEngineTooOld, true},
	{"error while handling argument", management.ErrEngineTooOld, true},
	{"out of memory", management.ErrEngineOutOfMemory, false},
	{"failed to allocate", management.ErrEngineOutOfMemory, false},
	{"cudamalloc failed", management.ErrEngineOutOfMemory, false},
	{"failed to load model", management.ErrModelLoadFailed, true},
	{"error loading model", management.ErrModelLoadFailed, true},
}

// diagMaxLine bounds the bytes of one line that are examined; longer lines are truncated.
const diagMaxLine = 4096

// diagnostics scans engine output line by line and remembers only the best matching rule.
// It never stores or forwards the output itself (it can contain prompts); it is an io.Writer.
type diagnostics struct {
	mu   sync.Mutex
	line []byte
	best int // index into diagRules; len(diagRules) = none
}

func newDiagnostics() *diagnostics { return &diagnostics{best: len(diagRules)} }

func (d *diagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			d.scan()
			continue
		}
		if len(d.line) < diagMaxLine {
			d.line = append(d.line, b)
		}
	}
	return len(p), nil
}

func (d *diagnostics) scan() {
	line := strings.ToLower(string(d.line))
	d.line = d.line[:0]
	for i := 0; i < d.best; i++ {
		if strings.Contains(line, diagRules[i].fragment) {
			d.best = i
			return
		}
	}
}

// result returns the report code for the output seen so far and whether retrying is pointless.
// A trailing line without newline is included. Unrecognised output yields engine_failed.
func (d *diagnostics) result() (code string, deterministic bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.line) > 0 {
		d.scan()
	}
	if d.best >= len(diagRules) {
		return management.ErrEngineFailed, false
	}
	r := diagRules[d.best]
	return r.code, r.deterministic
}

// classify is the single-shot form used by tests: the code for a complete output text.
func classify(output string) (string, bool) {
	d := newDiagnostics()
	d.Write([]byte(output))
	return d.result()
}
