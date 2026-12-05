package agent

import (
	"strings"
	"testing"

	"localaiserver/internal/management"
)

func TestDiagnosticsReportsOffload(t *testing.T) {
	const gpuBuf = "load_tensors:      Vulkan0 model buffer size =    57.95 MiB\n"
	const cpuBuf = "load_tensors:   CPU_Mapped model buffer size = 1 MiB\n"
	const listen = "srv  server_on_listening: listening on http://127.0.0.1:1\n"
	cases := []struct {
		name, out  string
		gpu, total int
		seen       bool
	}{
		{"all layers", "load_tensors: offloaded 33/33 layers to GPU\n" + gpuBuf + listen, 33, 33, true},
		{"partial", "load_tensors: offloaded 7/13 layers to GPU\n" + cpuBuf + gpuBuf + listen, 7, 13, true},
		{"buffer first", gpuBuf + "load_tensors: offloaded 5/5 layers to GPU\n" + listen, 5, 5, true},
		{"cpu only run is reported as 0 layers", "load_tensors: offloaded 7/7 layers to GPU\n" + cpuBuf + listen, 0, 7, true},
		{"nothing before startup ends", "load_tensors: offloaded 7/7 layers to GPU\n" + gpuBuf, 0, 0, false},
		{"no layer line", gpuBuf + listen, 0, 0, false},
		{"output layer only", "load_tensors: offloading output layer to GPU\n" + gpuBuf + listen, 0, 0, false},
		{"more than total", "offloaded 9/3 layers to GPU\n" + gpuBuf + listen, 0, 0, false},
		{"not a number", "offloaded x/3 layers to GPU\n" + gpuBuf + listen, 0, 0, false},
	}
	for _, c := range cases {
		d := newDiagnostics()
		var gpu, total int
		seen := false
		d.onOffload = func(g, n int) { gpu, total, seen = g, n, true }
		_, _ = d.Write([]byte(c.out))
		d.result()
		if seen != c.seen || gpu != c.gpu || total != c.total {
			t.Errorf("%s: got %d/%d seen=%v", c.name, gpu, total, seen)
		}
	}
}

// A prompt echoed by the engine's debug output after startup must not look like a permanent failure.
func TestDiagnosticsIgnoresOutputAfterReady(t *testing.T) {
	d := newDiagnostics()
	_, _ = d.Write([]byte("srv  server_on_listening: listening on http://127.0.0.1:1\n"))
	_, _ = d.Write([]byte("slot: prompt \"unknown argument, failed to load model\"\nfailed to load model\n"))
	_, _ = d.Write([]byte("partial line failed to load model"))
	if code, det := d.result(); code != management.ErrEngineFailed || det {
		t.Fatalf("got %s/%v", code, det)
	}
}

// Runtimes that never print "listening on" still stop matching once the agent's health probe succeeds.
func TestDiagnosticsMarkReadyStopsMatching(t *testing.T) {
	d := newDiagnostics()
	var set scannerSet
	set.set("127.0.0.1:1", d)
	set.markReady("127.0.0.1:1")
	set.markReady("other:2") // unknown host: no-op
	_, _ = d.Write([]byte("slot: prompt \"failed to load model\"\n"))
	if code, det := d.result(); code != management.ErrEngineFailed || det {
		t.Fatalf("got %s/%v", code, det)
	}
}

func TestClassifyEngineOutput(t *testing.T) {
	cases := []struct {
		out  string
		code string
		det  bool
	}{
		{"error: invalid argument: --fit\n", management.ErrEngineTooOld, true},
		{"CUDA error: invalid argument\n  current device: 0\n", management.ErrEngineFailed, false},
		{"error: unknown argument: --kv-unified", management.ErrEngineTooOld, true},
		{
			"ggml_cuda: cudaMalloc failed: out of memory\nllama_model_load: error loading model\nfailed to load model",
			management.ErrEngineOutOfMemory,
			false,
		},
		{"unable to allocate: failed to allocate CPU buffer", management.ErrEngineOutOfMemory, false},
		{"llama_model_load: error loading model: bad magic\n", management.ErrModelLoadFailed, true},
		{"srv load_model: failed to load model, 'x.gguf'\n", management.ErrModelLoadFailed, true},
		{"K cache type q8_0 with block size 32 does not divide n_embd_head_k=48\nsome crash\n", management.ErrEngineFailed, false},
		{"segmentation fault\n", management.ErrEngineFailed, false},
		{"", management.ErrEngineFailed, false},
		{"ERROR: INVALID ARGUMENT: --FOO", management.ErrEngineTooOld, true},
	}
	for _, c := range cases {
		code, det := classify(c.out)
		if code != c.code || det != c.det {
			t.Errorf("%q: got %s/%v want %s/%v", c.out, code, det, c.code, c.det)
		}
	}
}

func TestDiagnosticsBoundedAndChunked(t *testing.T) {
	d := newDiagnostics()
	d.Write([]byte("failed to al"))
	d.Write([]byte("locate buffer\n"))
	d.Write([]byte(strings.Repeat("x", 1<<20))) // endless line: only the first diagMaxLine bytes are kept
	if len(d.line) > diagMaxLine {
		t.Fatal("line buffer unbounded")
	}
	if code, _ := d.result(); code != management.ErrEngineOutOfMemory {
		t.Fatal(code)
	}
}
