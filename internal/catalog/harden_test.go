package catalog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"localaiserver/internal/management"
)

func unixOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file checks are Unix-only")
	}
}

func TestLoadLocalRejectsSymlink(t *testing.T) {
	defer ResetLocal()
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	_ = os.WriteFile(real, []byte(entry(nil)), 0o600)
	link := filepath.Join(dir, "catalog.local.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	err := LoadLocal(link)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink accepted: %v", err)
	}
}

func TestLoadLocalParentDirWritable(t *testing.T) {
	unixOnly(t)
	defer ResetLocal()
	dir := t.TempDir()
	p := filepath.Join(dir, "c.json")
	_ = os.WriteFile(p, []byte(entry(nil)), 0o600)
	_ = os.Chmod(dir, 0o777)
	err := LoadLocal(p)
	if err == nil || !strings.Contains(err.Error(), "parent directory") {
		t.Fatalf("writable parent accepted: %v", err)
	}
	_ = os.Chmod(dir, 0o755)
	if err := LoadLocal(p); err != nil {
		t.Fatal(err)
	}
}

func TestLoadLocalOwner(t *testing.T) {
	unixOnly(t)
	if os.Geteuid() == 0 {
		t.Skip("running as root: root-owned files are always accepted, so a foreign-owner negative case cannot be built")
	}
	// Positive path only: a file owned by the current user passes (a foreign owner needs root to set up).
	p := filepath.Join(t.TempDir(), "c.json")
	_ = os.WriteFile(p, []byte(entry(nil)), 0o600)
	defer ResetLocal()
	if err := LoadLocal(p); err != nil {
		t.Fatal(err)
	}
}

func TestPinFormatValidation(t *testing.T) {
	defer ResetLocal()
	for name, c := range map[string]struct {
		k, v string
		ok   bool
	}{
		"good commit":  {"commit", strings.Repeat("a", 40), true},
		"short commit": {"commit", "abc", false},
		"upper commit": {"commit", strings.Repeat("A", 40), false},
		"good sha":     {"sha256", strings.Repeat("0", 64), true},
		"bad sha":      {"sha256", strings.Repeat("g", 64), false},
	} {
		ResetLocal()
		p := filepath.Join(t.TempDir(), "c.json")
		_ = os.WriteFile(p, []byte(entry(func(m map[string]string) { m[c.k] = c.v })), 0o600)
		if err := LoadLocal(p); (err == nil) != c.ok {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestPinnedResolveAndValidModel(t *testing.T) {
	defer ResetLocal()
	pinC, pinH := strings.Repeat("a", 40), strings.Repeat("b", 64)
	p := filepath.Join(t.TempDir(), "c.json")
	_ = os.WriteFile(p, []byte(entry(func(m map[string]string) { m["commit"] = pinC; m["sha256"] = pinH })), 0o600)
	if err := LoadLocal(p); err != nil {
		t.Fatal(err)
	}
	serve := func(sha, hash string, path *string) *http.Client {
		return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			*path = r.URL.Path
			b, _ := json.Marshal(map[string]any{
				"sha":      sha,
				"siblings": []any{map[string]any{"rfilename": "beispiel-q4.gguf", "size": 5, "lfs": map[string]any{"sha256": hash}}},
			})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
		})}
	}
	var path string
	m, err := Resolve(context.Background(), serve(pinC, pinH, &path), "beispiel-modell")
	if err != nil || m.Commit != pinC {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, "/revision/"+pinC) {
		t.Fatalf("pinned revision not requested: %s", path)
	}
	if _, err = Resolve(context.Background(), serve(strings.Repeat("c", 40), pinH, &path), "beispiel-modell"); err == nil {
		t.Fatal("commit mismatch accepted")
	}
	if _, err = Resolve(context.Background(), serve(pinC, strings.Repeat("c", 64), &path), "beispiel-modell"); err == nil {
		t.Fatal("sha mismatch accepted")
	}
	mm := management.Model{
		ID:         "beispiel-modell",
		Repository: "beispiel-org/beispiel-modell-GGUF",
		Filename:   "beispiel-q4.gguf",
		Commit:     pinC,
		SHA256:     pinH,
		Size:       5,
	}
	if !ValidModel(mm) {
		t.Fatal("pinned model rejected")
	}
	mm.Commit = strings.Repeat("c", 40)
	if ValidModel(mm) {
		t.Fatal("older commit accepted by agent")
	}
	mm.Commit, mm.SHA256 = pinC, strings.Repeat("c", 64)
	if ValidModel(mm) {
		t.Fatal("other hash accepted by agent")
	}
}
