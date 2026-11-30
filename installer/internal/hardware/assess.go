package hardware

import (
	"fmt"
	"slices"
)

// Level rates one aspect of the computer, or the computer as a whole.
type Level string

// Levels in increasing severity; the order is used to combine findings.
const (
	Good         Level = "good"         // runs the model well
	Limited      Level = "limited"      // runs, but slowly or tightly
	Insufficient Level = "insufficient" // the model will not run here
)

var severity = []Level{Good, Limited, Insufficient}

// Requirement describes the model a computer is assessed for.
type Requirement struct {
	Model      string
	ModelBytes uint64
}

// Gemma4 is the default model of the KI-Basis catalog (core package
// internal/catalog: Gemma 4 26B A4B, QAT Q4_0, GGUF). The installer must not
// import the core, and the catalog resolves the exact file size online, so
// this is an estimate: 26 billion parameters at about 4.5 bits each. The core
// checks the real size again before it downloads the model.
var Gemma4 = Requirement{Model: "Gemma 4 26B", ModelBytes: 15 * GiB}

// Headroom beyond the model file itself.
const (
	memoryHeadroom = 4 * GiB // context cache, operating system, other programs
	tightMemory    = 2 * GiB // below this headroom (OS, context cache) the model does not fit
	diskHeadroom   = 3 * GiB // programs, engine incl. GPU libraries, updates
)

// Finding is one rated aspect with an explanation for the user (German).
type Finding struct {
	Topic string `json:"topic"`
	Level Level  `json:"level"`
	Text  string `json:"text"`
}

// Assessment is the overall advice.
type Assessment struct {
	Level    Level     `json:"level"`
	Findings []Finding `json:"findings"`
}

// Assess rates report against req. Unknown values rate as Limited, so that
// a failed measurement neither blocks nor falsely reassures.
func Assess(r Report, req Requirement) Assessment {
	findings := []Finding{memory(r, req), disk(r, req), accelerator(r, req)}
	overall := Good
	for _, f := range findings {
		if slices.Index(severity, f.Level) > slices.Index(severity, overall) {
			overall = f.Level
		}
	}
	return Assessment{Level: overall, Findings: findings}
}

func memory(r Report, req Requirement) Finding {
	f := Finding{Topic: "Arbeitsspeicher"}
	recommended := req.ModelBytes + memoryHeadroom
	switch {
	case r.MemoryBytes == 0:
		f.Level, f.Text = Limited, "Konnte nicht ermittelt werden."
	case r.MemoryBytes >= recommended:
		f.Level, f.Text = Good, fmt.Sprintf("%s – ausreichend für %s.", gb(r.MemoryBytes), req.Model)
	case r.MemoryBytes >= req.ModelBytes+tightMemory:
		f.Level, f.Text = Limited, fmt.Sprintf("%s – knapp für %s (empfohlen: %s). Andere Programme während der Nutzung schließen.",
			gb(r.MemoryBytes), req.Model, gb(recommended))
	default:
		f.Level, f.Text = Insufficient, fmt.Sprintf("%s – zu wenig für %s (empfohlen: %s). Dieser Rechner kann trotzdem andere Server verwalten.",
			gb(r.MemoryBytes), req.Model, gb(recommended))
	}
	return f
}

func disk(r Report, req Requirement) Finding {
	f := Finding{Topic: "Freier Speicherplatz"}
	needed := req.ModelBytes + diskHeadroom
	switch {
	case r.FreeDiskBytes == 0:
		f.Level, f.Text = Limited, "Konnte nicht ermittelt werden."
	case r.FreeDiskBytes >= needed:
		f.Level, f.Text = Good, fmt.Sprintf("%s frei – ausreichend.", gb(r.FreeDiskBytes))
	default:
		f.Level, f.Text = Insufficient, fmt.Sprintf("%s frei – für %s werden etwa %s benötigt.",
			gb(r.FreeDiskBytes), req.Model, gb(needed))
	}
	return f
}

func accelerator(r Report, req Requirement) Finding {
	f := Finding{Topic: "Grafikkarte"}
	if r.AppleSilicon() {
		f.Level, f.Text = Good, "Apple Silicon – wird über Metal genutzt."
		return f
	}
	if len(r.NVIDIA) > 0 {
		gpu := largest(r.NVIDIA)
		if gpu.MemoryBytes >= req.ModelBytes+tightMemory {
			f.Level, f.Text = Good, fmt.Sprintf("%s (%s) – wird vollständig genutzt.", gpu.Name, gb(gpu.MemoryBytes))
		} else {
			f.Level, f.Text = Limited, fmt.Sprintf("%s (%s) – wird teilweise genutzt; der Rest läuft langsamer auf dem Prozessor.",
				gpu.Name, gb(gpu.MemoryBytes))
		}
		return f
	}
	if r.RenderNode {
		f.Level, f.Text = Limited, "Grafikkarte erkannt – Nutzung über Vulkan wird versucht, sonst Prozessor."
		return f
	}
	f.Level, f.Text = Limited, "Keine unterstützte Grafikkarte erkannt – Antworten kommen langsamer vom Prozessor."
	return f
}

func largest(gpus []GPU) GPU {
	return slices.MaxFunc(gpus, func(a, b GPU) int {
		switch {
		case a.MemoryBytes < b.MemoryBytes:
			return -1
		case a.MemoryBytes > b.MemoryBytes:
			return 1
		}
		return 0
	})
}

// gb formats bytes in whole GB (GiB), the unit operating systems show for RAM.
func gb(bytes uint64) string {
	return fmt.Sprintf("%d GB", (bytes+GiB/2)/GiB)
}
