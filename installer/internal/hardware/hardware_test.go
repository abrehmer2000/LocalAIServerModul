package hardware

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/installer/internal/platform"
)

var plenty = Report{Platform: platform.LinuxAMD64, MemoryBytes: 64 * GiB, FreeDiskBytes: 500 * GiB}

func findingFor(a Assessment, topic string) Finding {
	for _, f := range a.Findings {
		if f.Topic == topic {
			return f
		}
	}
	return Finding{}
}

func TestAssessMemoryTiers(t *testing.T) {
	cases := []struct {
		memory uint64
		want   Level
	}{
		{0, Limited},
		{8 * GiB, Insufficient},
		{16 * GiB, Insufficient}, // 15 GB model leaves too little for the OS
		{17 * GiB, Limited},
		{19 * GiB, Good},
		{64 * GiB, Good},
	}
	for _, c := range cases {
		r := plenty
		r.MemoryBytes = c.memory
		if got := findingFor(Assess(r, Gemma4), "Arbeitsspeicher").Level; got != c.want {
			t.Errorf("%d GiB: level %s, want %s", c.memory/GiB, got, c.want)
		}
	}
}

func TestAssessDisk(t *testing.T) {
	r := plenty
	r.FreeDiskBytes = 10 * GiB
	f := findingFor(Assess(r, Gemma4), "Freier Speicherplatz")
	if f.Level != Insufficient || !strings.Contains(f.Text, "18 GB") {
		t.Fatalf("finding %+v", f)
	}
}

func TestAssessAccelerators(t *testing.T) {
	cases := map[string]struct {
		report Report
		want   Level
		text   string
	}{
		"apple silicon": {Report{Platform: platform.DarwinARM64}, Good, "Metal"},
		"large nvidia":  {Report{Platform: platform.WindowsAMD64, NVIDIA: []GPU{{"Small", 8 * GiB}, {"RTX 4090", 24 * GiB}}}, Good, "RTX 4090"},
		"small nvidia":  {Report{Platform: platform.LinuxAMD64, NVIDIA: []GPU{{"RTX 3060", 12 * GiB}}}, Limited, "teilweise"},
		"render node":   {Report{Platform: platform.LinuxAMD64, RenderNode: true}, Limited, "Vulkan"},
		"none":          {Report{Platform: platform.WindowsAMD64}, Limited, "Prozessor"},
	}
	for name, c := range cases {
		f := findingFor(Assess(c.report, Gemma4), "Grafikkarte")
		if f.Level != c.want || !strings.Contains(f.Text, c.text) {
			t.Errorf("%s: finding %+v, want level %s mentioning %q", name, f, c.want, c.text)
		}
	}
}

func TestOverallLevelIsTheWorstFinding(t *testing.T) {
	r := plenty
	r.NVIDIA = []GPU{{"RTX 4090", 24 * GiB}}
	if got := Assess(r, Gemma4).Level; got != Good {
		t.Fatalf("strong machine rated %s", got)
	}
	r.FreeDiskBytes = 1 * GiB
	if got := Assess(r, Gemma4).Level; got != Insufficient {
		t.Fatalf("full disk rated %s", got)
	}
}

func TestParseNvidiaSMI(t *testing.T) {
	gpus := parseNvidiaSMI("NVIDIA GeForce RTX 4090, 24564\n\ngarbage\nNVIDIA A100, 81920\n, 100\n")
	if len(gpus) != 2 || gpus[0].Name != "NVIDIA GeForce RTX 4090" || gpus[1].MemoryBytes != 81920<<20 {
		t.Fatalf("parsed %+v", gpus)
	}
}

func TestProbeMeasuresThisComputer(t *testing.T) {
	r := Probe(context.Background(), filepath.Join(t.TempDir(), "not", "yet", "created"))
	if r.MemoryBytes == 0 || r.FreeDiskBytes == 0 {
		t.Fatalf("probe found nothing: %+v", r)
	}
	if r.Platform != platform.Host() {
		t.Fatalf("platform %v", r.Platform)
	}
}
