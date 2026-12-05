package agent

import (
	"strconv"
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

	// onOffload is called once at the end of the engine's startup with the layers it put on the GPU (0 when the
	// log shows no GPU buffer: llama.cpp prints "offloaded N/M" for CPU-only runs too). It runs outside d.mu.
	onOffload func(gpu, total int)
	off       [2]int
	haveOff   bool
	gpuBuffer bool
	// ready is set when the engine starts listening. From then on prompts can reach the engine, whose debug
	// output may echo them, so nothing is matched any more (a prompt must not be able to stop restarts).
	ready bool
}

// isGPUBuffer reports a lower-cased "load_tensors:   Vulkan0 model buffer size = ..." line of a non-CPU device.
func isGPUBuffer(line string) bool {
	_, rest, ok := strings.Cut(line, "load_tensors:")
	dev, _, found := strings.Cut(rest, " model buffer size")
	dev = strings.TrimSpace(dev)
	return ok && found && dev != "" && !strings.HasPrefix(dev, "cpu")
}

// parseOffload extracts N and M from llama.cpp's "load_tensors: offloaded 33/33 layers to GPU" line (lower-cased).
func parseOffload(line string) (gpu, total int, ok bool) {
	_, rest, found := strings.Cut(line, "offloaded ")
	if !found {
		return 0, 0, false
	}
	pair, tail, _ := strings.Cut(rest, " ")
	if !strings.HasPrefix(tail, "layers to gpu") {
		return 0, 0, false
	}
	a, b, found := strings.Cut(pair, "/")
	g, err1 := strconv.Atoi(a)
	t, err2 := strconv.Atoi(b)
	if !found || err1 != nil || err2 != nil || g < 0 || g > t {
		return 0, 0, false
	}
	return g, t, true
}

// newDiagnostics returns a scanner with no match yet.
func newDiagnostics() *diagnostics { return &diagnostics{best: len(diagRules)} }

// Write scans p for diagnostic fragments and always reports it as fully consumed. After startup it only drains.
func (d *diagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	if d.ready {
		d.mu.Unlock()
		return len(p), nil
	}
	fire := false
	for _, b := range p {
		if b == '\n' {
			fire = d.scan() || fire
			if d.ready {
				break
			}
			continue
		}
		if len(d.line) < diagMaxLine {
			d.line = append(d.line, b)
		}
	}
	gpu, total := d.off[0], d.off[1]
	d.mu.Unlock()
	if fire && d.onOffload != nil {
		d.onOffload(gpu, total)
	}
	return len(p), nil
}

// scan examines one line; it returns true when startup just ended with a known layer count.
func (d *diagnostics) scan() bool {
	line := strings.ToLower(string(d.line))
	d.line = d.line[:0]
	if g, t, ok := parseOffload(line); ok {
		d.off, d.haveOff = [2]int{g, t}, true
	}
	d.gpuBuffer = d.gpuBuffer || isGPUBuffer(line)
	for i := 0; i < d.best; i++ {
		if strings.Contains(line, diagRules[i].fragment) {
			d.best = i
			break
		}
	}
	if strings.Contains(line, "listening on") {
		return d.finishStartup()
	}
	return false
}

// finishStartup ends rule matching (d.mu held) and returns true when a layer count is known.
func (d *diagnostics) finishStartup() bool {
	d.ready = true
	if d.haveOff && !d.gpuBuffer {
		d.off[0] = 0
	}
	return d.haveOff
}

// markReady is called when the agent's own health probe succeeded: some runtimes never print "listening on".
func (d *diagnostics) markReady() {
	d.mu.Lock()
	if d.ready {
		d.mu.Unlock()
		return
	}
	fire := d.finishStartup()
	gpu, total := d.off[0], d.off[1]
	d.mu.Unlock()
	if fire && d.onOffload != nil {
		d.onOffload(gpu, total)
	}
}

// scannerSet maps an engine host:port to the scanner of its process, so a successful health probe can end matching.
type scannerSet struct{ m sync.Map }

func (s *scannerSet) set(host string, d *diagnostics) {
	if s != nil && host != "" {
		s.m.Store(host, d)
	}
}

func (s *scannerSet) markReady(host string) {
	if s == nil {
		return
	}
	if d, ok := s.m.Load(host); ok {
		d.(*diagnostics).markReady()
	}
}

// result returns the report code for the output seen so far and whether retrying is pointless.
// A trailing line without newline is included. Unrecognised output yields engine_failed.
func (d *diagnostics) result() (code string, deterministic bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.line) > 0 && !d.ready {
		d.scan()
	}
	if d.best >= len(diagRules) {
		return management.ErrEngineFailed, false
	}
	r := diagRules[d.best]
	return r.code, r.deterministic
}
