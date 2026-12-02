package agent

import (
	"strings"
	"testing"

	"localaiserver/internal/management"
)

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
