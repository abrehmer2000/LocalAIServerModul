package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

type entry struct {
	name, body, link string
	mode             int64
	dir              bool
}

func writeTarGz(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		switch {
		case e.dir:
			h.Typeflag, h.Size = tar.TypeDir, 0
		case e.link != "":
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.link, 0
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "test.tar.gz", buf.Bytes())
}

func writeZip(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := os.FileMode(e.mode)
		if mode == 0 {
			mode = 0o644
		}
		body := e.body
		if e.link != "" {
			mode, body = os.ModeSymlink|0o777, e.link
		}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "test.zip", buf.Bytes())
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func dest(t *testing.T) string {
	return filepath.Join(t.TempDir(), "out")
}

func TestExtractBothFormats(t *testing.T) {
	entries := []entry{
		{name: "build/", dir: true},
		{name: "build/bin/llama-server", body: "binary", mode: 0o755},
		{name: "LICENSE", body: "MIT"},
	}
	for name, file := range map[string]string{"zip": writeZip(t, entries), "tar.gz": writeTarGz(t, entries)} {
		t.Run(name, func(t *testing.T) {
			out := dest(t)
			if err := Extract(file, out, DefaultLimits); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(out, "build", "bin", "llama-server"))
			if err != nil || string(data) != "binary" {
				t.Fatalf("content %q, %v", data, err)
			}
			if runtime.GOOS != "windows" {
				info, _ := os.Stat(filepath.Join(out, "build", "bin", "llama-server"))
				if info.Mode().Perm()&0o100 == 0 {
					t.Errorf("executable bit lost: %v", info.Mode())
				}
			}
		})
	}
}

func TestExtractRejectsEscapingEntries(t *testing.T) {
	cases := map[string][]entry{
		"parent directory": {{name: "../evil", body: "x"}},
		"nested parent":    {{name: "a/../../evil", body: "x"}},
		"absolute path":    {{name: "/etc/evil", body: "x"}},
		"backslash":        {{name: `..\evil`, body: "x"}},
		"link outside":     {{name: "lib/link", link: "../../outside"}},
		"absolute link":    {{name: "link", link: "/etc/passwd"}},
	}
	for name, entries := range cases {
		for format, file := range map[string]string{"zip": writeZip(t, entries), "tar.gz": writeTarGz(t, entries)} {
			t.Run(name+"/"+format, func(t *testing.T) {
				if err := Extract(file, dest(t), DefaultLimits); !errors.Is(err, ErrUnsafe) {
					t.Fatalf("error %v, want ErrUnsafe", err)
				}
			})
		}
	}
}

func TestExtractAllowsLinksInsideArchive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links are rejected on Windows by design")
	}
	file := writeTarGz(t, []entry{
		{name: "lib/libllama.so.1", body: "library"},
		{name: "lib/libllama.so", link: "libllama.so.1"},
	})
	out := dest(t)
	if err := Extract(file, out, DefaultLimits); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "lib", "libllama.so"))
	if err != nil || string(data) != "library" {
		t.Fatalf("link does not resolve: %q, %v", data, err)
	}
}

func TestExtractEnforcesLimits(t *testing.T) {
	file := writeZip(t, []entry{{name: "a", body: "12345"}, {name: "b", body: "12345"}})
	if err := Extract(file, dest(t), Limits{MaxFiles: 1, MaxBytes: 1 << 20}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("file limit: error %v", err)
	}
	if err := Extract(file, dest(t), Limits{MaxFiles: 10, MaxBytes: 8}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("size limit: error %v", err)
	}
}

func TestExtractRefusesExistingDestinationAndUnknownFormats(t *testing.T) {
	file := writeZip(t, []entry{{name: "a", body: "x"}})
	if err := Extract(file, t.TempDir(), DefaultLimits); err == nil {
		t.Error("extracted into an existing directory")
	}
	if err := Extract(writeFile(t, "x.rar", []byte("x")), dest(t), DefaultLimits); err == nil {
		t.Error("accepted an unknown format")
	}
}

// A chain of links that is harmless entry by entry: "d" points to ".", then
// "d/up" points to ".." of "d" (lexically still inside), which really is the
// parent of the destination. Writing through it must be refused.
func TestExtractRefusesWritingThroughChainedLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links are rejected on Windows by design")
	}
	file := writeTarGz(t, []entry{
		{name: "d", link: "."},
		{name: "d/up", link: ".."},
		{name: "up/evil.txt", body: "escaped"},
	})
	out := dest(t)
	err := Extract(file, out, DefaultLimits)
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(out), "evil.txt")); statErr == nil {
		t.Fatal("a file was written outside the destination")
	}
	if err == nil {
		t.Fatal("chained links were accepted")
	}
}
