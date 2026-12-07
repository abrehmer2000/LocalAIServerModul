package engine

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/installer/internal/download"
	"localaiserver/installer/internal/hardware"
	"localaiserver/installer/internal/platform"
)

// fakeServer builds a small program that behaves like "llama-server
// --version": it prints output and exits with code.
func fakeServer(t *testing.T, output string, code int) []byte {
	t.Helper()
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go command not on PATH")
	}
	dir := t.TempDir()
	source := fmt.Sprintf("package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() {\n\tfmt.Println(%q)\n\tos.Exit(%d)\n}\n", output, code)
	for name, content := range map[string]string{"go.mod": "module fake\n\ngo 1.21\n", "main.go": source} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "server")
	cmd := exec.Command(goBinary, "build", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=", "GOTOOLCHAIN=local")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building fake server: %v\n%s", err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// zipOf returns a zip archive holding files (name → content), executable.
func zipOf(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0o755)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(content)
	}
	zw.Close()
	f.Close()
	data, _ := os.ReadFile(path)
	return data
}

// release serves archives over HTTPS and describes them as Archive values.
type release struct {
	server *httptest.Server
	files  map[string][]byte
}

func newRelease(t *testing.T) *release {
	r := &release{files: map[string][]byte{}}
	r.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		data, ok := r.files[strings.TrimPrefix(req.URL.Path, "/")]
		if !ok {
			http.NotFound(w, req)
			return
		}
		w.Write(data)
	}))
	t.Cleanup(r.server.Close)
	return r
}

func (r *release) add(name string, data []byte) Archive {
	r.files[name] = data
	sum := sha256.Sum256(data)
	return Archive{URL: r.server.URL + "/" + name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
}

func (r *release) installer(t *testing.T) Installer {
	return Installer{Client: r.server.Client(), CacheDir: t.TempDir()}
}

func TestInstallPutsVerifiedEngineAndExtraLibrariesInPlace(t *testing.T) {
	rel := newRelease(t)
	main := rel.add("llama-bin.zip", zipOf(t, map[string][]byte{
		"llama-b1/" + serverName(): fakeServer(t, "version: 42 (test)", 0),
		"llama-b1/libggml.so":      []byte("lib"),
		"LICENSE":                  []byte("MIT"),
	}))
	cudart := rel.add("cudart.zip", zipOf(t, map[string][]byte{"cudart/libcudart.so.12": []byte("cuda")}))
	target := filepath.Join(t.TempDir(), "runtime")

	var reported int64
	in := rel.installer(t)
	in.Progress = func(_ Variant, received, total int64) { reported = received }
	got, err := in.Install(context.Background(), []Variant{{ID: "cuda", Archives: []Archive{main, cudart}}}, target)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "version: 42 (test)" || got.Variant.ID != "cuda" {
		t.Fatalf("installed %+v", got)
	}
	for _, name := range []string{serverName(), "libggml.so", "libcudart.so.12", "LICENSE"} {
		if _, err := os.Stat(filepath.Join(target, name)); err != nil {
			t.Errorf("%s missing in target: %v", name, err)
		}
	}
	if reported != main.Size+cudart.Size {
		t.Errorf("progress ended at %d of %d bytes", reported, main.Size+cudart.Size)
	}
}

func TestInstallFallsBackWhenABuildDoesNotStart(t *testing.T) {
	rel := newRelease(t)
	broken := rel.add("gpu.zip", zipOf(t, map[string][]byte{serverName(): fakeServer(t, "missing driver", 1)}))
	cpu := rel.add("cpu.zip", zipOf(t, map[string][]byte{serverName(): fakeServer(t, "version: 7 (cpu)", 0)}))
	target := filepath.Join(t.TempDir(), "runtime")

	got, err := rel.installer(t).Install(context.Background(),
		[]Variant{{ID: "gpu", Archives: []Archive{broken}}, {ID: "cpu", Archives: []Archive{cpu}}}, target)
	if err != nil {
		t.Fatal(err)
	}
	if got.Variant.ID != "cpu" {
		t.Fatalf("installed %s, want the CPU fallback", got.Variant.ID)
	}
}

func TestInstallReportsEveryFailedCandidate(t *testing.T) {
	rel := newRelease(t)
	tampered := rel.add("a.zip", []byte("original"))
	rel.files["a.zip"] = []byte("tampered")
	noServer := rel.add("b.zip", zipOf(t, map[string][]byte{"README": []byte("x")}))

	_, err := rel.installer(t).Install(context.Background(),
		[]Variant{{ID: "first", Archives: []Archive{tampered}}, {ID: "second", Archives: []Archive{noServer}}},
		filepath.Join(t.TempDir(), "runtime"))
	if !errors.Is(err, download.ErrChecksumMismatch) || !strings.Contains(err.Error(), "second") {
		t.Fatalf("error %v should report both candidates", err)
	}
}

func TestInstallWithoutCandidates(t *testing.T) {
	if _, err := (Installer{}).Install(context.Background(), nil, t.TempDir()); !errors.Is(err, ErrNoBuild) {
		t.Fatalf("error %v, want ErrNoBuild", err)
	}
}

func TestCandidatesOrderFollowsHardware(t *testing.T) {
	m, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		report hardware.Report
		want   []Accelerator
	}{
		"mac":            {hardware.Report{Platform: platform.DarwinARM64}, []Accelerator{Metal}},
		"windows nvidia": {hardware.Report{Platform: platform.WindowsAMD64, NVIDIA: []hardware.GPU{{Name: "RTX"}}}, []Accelerator{CUDA, CPU}},
		"windows plain":  {hardware.Report{Platform: platform.WindowsAMD64}, []Accelerator{CPU}},
		"linux nvidia":   {hardware.Report{Platform: platform.LinuxAMD64, NVIDIA: []hardware.GPU{{Name: "RTX"}}}, []Accelerator{CUDA, Vulkan, CPU}},
		"linux gpu":      {hardware.Report{Platform: platform.LinuxAMD64, RenderNode: true}, []Accelerator{Vulkan, CPU}},
		"linux server":   {hardware.Report{Platform: platform.LinuxAMD64}, []Accelerator{CPU}},
	}
	for name, c := range cases {
		var got []Accelerator
		for _, v := range m.Candidates(c.report) {
			got = append(got, v.Accelerator)
		}
		if strings.Join(acceleratorNames(got), ",") != strings.Join(acceleratorNames(c.want), ",") {
			t.Errorf("%s: candidates %v, want %v", name, got, c.want)
		}
	}
}

func acceleratorNames(as []Accelerator) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = string(a)
	}
	return out
}

// The installer embeds this file; it must be valid and offer a CPU build
// for every platform that has any build, as the last-resort fallback.
func TestPinnedManifestIsValidAndHasCPUFallbacks(t *testing.T) {
	m, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	hasCPU := map[string]bool{}
	for _, v := range m.Variants {
		if v.Accelerator == CPU || v.Accelerator == Metal {
			hasCPU[v.Platform] = true
		}
	}
	for _, v := range m.Variants {
		if !hasCPU[v.Platform] {
			t.Errorf("%s has GPU builds but no CPU fallback", v.Platform)
		}
	}
}
