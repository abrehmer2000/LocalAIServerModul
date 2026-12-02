package runtimes

import (
	"errors"
	"strings"
	"testing"
)

func TestEmbeddedAllowlistIsValid(t *testing.T) {
	l, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) == 0 {
		t.Fatal("empty allowlist")
	}
	for _, e := range l.Entries {
		if !strings.HasPrefix(e.Version, "b") || !strings.Contains(e.ID, e.Backend) {
			t.Errorf("entry %s inconsistent", e.ID)
		}
		if (e.Backend == "cuda" && e.OS == "windows") != (len(e.Extra) > 0) {
			t.Errorf("entry %s: companion archive only expected for Windows CUDA", e.ID)
		}
	}
}

func TestParseAllowlistRejectsUnsafeEntries(t *testing.T) {
	const hash = "a2030e4080284c345ff31209ca4db1221ff31c3e9fa418a326f5740682d73ed2"
	entry := func(url, sha string, size string) string {
		return `{"entries":[{"id":"x","binary":"llama-server","url":"` + url + `","sha256":"` + sha + `","size":` + size + `}]}`
	}
	for name, doc := range map[string]string{
		"http":         entry("http://github.com/a.zip", hash, "5"),
		"foreign host": entry("https://example.com/a.zip", hash, "5"),
		"bad hash":     entry("https://github.com/a.zip", "abc", "5"),
		"zero size":    entry("https://github.com/a.zip", hash, "0"),
		"huge size":    entry("https://github.com/a.zip", hash, "99999999999"),
		"no id":        `{"entries":[{"binary":"b"}]}`,
		"not json":     `nope`,
	} {
		if _, err := ParseAllowlist([]byte(doc)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := ParseAllowlist([]byte(entry("https://github.com/a.zip", hash, "5"))); err != nil {
		t.Errorf("valid entry rejected: %v", err)
	}
}

func TestSelect(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, os, arch, backend, vendor string
		want                            string // backend of the chosen entry; "" = ErrUnsupported
	}{
		{"mac arm", "darwin", "arm64", "metal", "apple", "metal"},
		{"mac arm without detection", "darwin", "arm64", "", "", "metal"},
		{"mac intel", "darwin", "amd64", "cpu", "", "cpu"},
		{"windows nvidia", "windows", "amd64", "cuda", "nvidia", "cuda"},
		{"windows nvidia by vendor", "windows", "amd64", "", "nvidia", "cuda"},
		{"windows amd falls back to vulkan", "windows", "amd64", "rocm", "amd", "vulkan"},
		{"windows intel gpu", "windows", "amd64", "vulkan", "intel", "vulkan"},
		{"windows cpu", "windows", "amd64", "cpu", "", "cpu"},
		{"linux nvidia uses vulkan", "linux", "amd64", "cuda", "nvidia", "vulkan"},
		{"linux amd uses vulkan", "linux", "amd64", "rocm", "amd", "vulkan"},
		{"linux cpu", "linux", "amd64", "cpu", "", "cpu"},
		{"linux arm gpu falls back to cpu", "linux", "arm64", "vulkan", "", "cpu"},
		{"linux arm cpu", "linux", "arm64", "cpu", "", "cpu"},
		{"windows arm", "windows", "arm64", "cpu", "", ""},
		{"freebsd", "freebsd", "amd64", "cpu", "", ""},
		{"linux 386", "linux", "386", "cpu", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e, err := Select(c.os, c.arch, c.backend, c.vendor)
			if c.want == "" {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("err = %v, want ErrUnsupported", err)
				}
				return
			}
			if err != nil || e.Backend != c.want || e.OS != c.os || e.Arch != c.arch {
				t.Fatalf("got %+v err %v, want backend %s", e, err, c.want)
			}
		})
	}
}
