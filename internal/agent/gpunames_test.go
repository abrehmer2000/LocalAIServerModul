package agent

import (
	"testing"

	"localaiserver/internal/engine"
)

func TestParseRocmGPUsNames(t *testing.T) {
	mem := `{"card1":{"VRAM Total Memory (B)":"25753026560"},"card0":{"VRAM Total Memory (B)":"25753026560"}}`
	names := `{"card0":{"Card Series":"Radeon RX 7900 XTX","Card Model":"0x744c"},"card1":{"Card Series":"Radeon RX 7900 XTX\u001b[0m"}}`
	g := parseRocmGPUs(mem, names)
	if len(g) != 2 || g[0].Name != "Radeon RX 7900 XTX" || g[1].Index != 1 || g[1].Name != "Radeon RX 7900 XTX[0m" {
		t.Fatalf("%+v", g)
	}
	if g := parseRocmGPUs(mem, "garbage"); len(g) != 2 || g[0].Name != "AMD GPU" {
		t.Fatalf("fallback %+v", g)
	}
	if parseRocmGPUs("nope", names) != nil {
		t.Fatal("garbage accepted")
	}
}

func TestParseAppleBrand(t *testing.T) {
	if parseAppleBrand("Apple M2 Pro\n") != "Apple M2 Pro" {
		t.Fatal()
	}
	if parseAppleBrand("") != "Apple Silicon" || parseAppleBrand("Intel(R) Core(TM)") != "Apple Silicon" {
		t.Fatal("no generic fallback")
	}
}

func TestHardwareInfoPerGPU(t *testing.T) {
	h := Hardware{Backend: engine.BackendCUDA, GPUs: []GPU{{VRAMBytes: 1}, {VRAMBytes: 2, Index: 1}}}
	if v := h.Info().GPUVRAM; len(v) != 2 || v[1] != 2 {
		t.Fatal(v)
	}
	n := parseNvidiaGPUs("A, 1000\nB, 2000\n")
	if len(n) != 2 || n[1].Index != 1 || n[1].VRAMBytes != 2000<<20 {
		t.Fatal(n)
	}
}
