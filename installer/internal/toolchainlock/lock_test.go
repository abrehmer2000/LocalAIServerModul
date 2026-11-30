package toolchainlock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"localaiserver/installer/internal/platform"
)

func validLock() Lock {
	l := Lock{Source: "https://go.dev/dl/", Version: "go1.27.4"}
	for _, p := range platform.Supported() {
		extension := ".tar.gz"
		if p.OS == "windows" {
			extension = ".zip"
		}
		l.Archives = append(l.Archives, Archive{
			Platform: p,
			Filename: "go1.27.4." + p.String() + extension,
			SHA256:   strings.Repeat("a", 64),
		})
	}
	return l
}

func TestWriteThenParseRoundTrips(t *testing.T) {
	want := validLock()
	var b strings.Builder
	if err := want.Write(&b); err != nil {
		t.Fatal(err)
	}
	got, err := Parse(strings.NewReader(b.String()))
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, b.String())
	}
	if got.Source != want.Source || got.Version != want.Version {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for _, a := range want.Archives {
		if g, _ := got.Archive(a.Platform); g != a {
			t.Errorf("%s: got %+v, want %+v", a.Platform, g, a)
		}
	}
}

func TestValidateRejectsMalformedLocks(t *testing.T) {
	cases := map[string]func(*Lock){
		"plain http source":    func(l *Lock) { l.Source = "http://go.dev/dl/" },
		"source without slash": func(l *Lock) { l.Source = "https://go.dev/dl" },
		"prerelease version":   func(l *Lock) { l.Version = "go1.28rc1" },
		"missing platform":     func(l *Lock) { l.Archives = l.Archives[1:] },
		"uppercase checksum":   func(l *Lock) { l.Archives[0].SHA256 = strings.Repeat("A", 64) },
		"short checksum":       func(l *Lock) { l.Archives[0].SHA256 = "abc" },
		"wrong file name":      func(l *Lock) { l.Archives[0].Filename = "go1.27.3.darwin-amd64.tar.gz" },
		"zip on unix":          func(l *Lock) { l.Archives[0].Filename = "go1.27.4.darwin-amd64.zip" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			l := validLock()
			mutate(&l)
			if err := l.Validate(); err == nil {
				t.Fatal("Validate succeeded, want error")
			}
		})
	}
}

func TestParseRejectsDuplicatesAndUnknownKeys(t *testing.T) {
	var b strings.Builder
	if err := validLock().Write(&b); err != nil {
		t.Fatal(err)
	}
	base := b.String()
	for name, extra := range map[string]string{
		"duplicate version":  "version go1.27.4\n",
		"duplicate platform": "linux-amd64 go1.27.4.linux-amd64.tar.gz " + strings.Repeat("b", 64) + "\n",
		"unknown key":        "mirror https://example.com/\n",
		"missing checksum":   "plan9-amd64 go1.27.4.plan9-amd64.tar.gz\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(strings.NewReader(base + extra)); err == nil {
				t.Fatal("Parse succeeded, want error")
			}
		})
	}
}

// The bootstrap scripts trust this file; it must always be complete and well formed.
func TestCommittedLockFileIsValid(t *testing.T) {
	f, err := os.Open(filepath.Join("..", "..", "bootstrap", "toolchain.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := Parse(f); err != nil {
		t.Fatal(err)
	}
}
