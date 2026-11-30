package main

import (
	"strings"
	"testing"

	"localaiserver/installer/internal/platform"
)

func fakeRelease(version string, stable bool) release {
	r := release{Version: version, Stable: stable}
	for _, p := range platform.Supported() {
		extension := ".tar.gz"
		if p.OS == "windows" {
			extension = ".zip"
		}
		r.Files = append(r.Files,
			file{Filename: version + "." + p.String() + extension, OS: p.OS, Arch: p.Arch, SHA256: strings.Repeat("c", 64), Kind: "archive"},
			file{Filename: version + "." + p.String() + ".pkg", OS: p.OS, Arch: p.Arch, SHA256: strings.Repeat("d", 64), Kind: "installer"},
		)
	}
	return r
}

func TestLockForPicksNewestStableByDefault(t *testing.T) {
	releases := []release{fakeRelease("go1.28rc1", false), fakeRelease("go1.27.4", true), fakeRelease("go1.27.3", true)}
	lock, err := lockFor(releases, "")
	if err != nil {
		t.Fatal(err)
	}
	if lock.Version != "go1.27.4" {
		t.Fatalf("version %s, want go1.27.4", lock.Version)
	}
	a, _ := lock.Archive(platform.DarwinARM64)
	if a.Filename != "go1.27.4.darwin-arm64.tar.gz" {
		t.Fatalf("picked %q, want the archive rather than the installer", a.Filename)
	}
}

func TestLockForPinsRequestedVersion(t *testing.T) {
	lock, err := lockFor([]release{fakeRelease("go1.27.4", true), fakeRelease("go1.27.3", true)}, "go1.27.3")
	if err != nil {
		t.Fatal(err)
	}
	if lock.Version != "go1.27.3" {
		t.Fatalf("version %s, want go1.27.3", lock.Version)
	}
}

func TestLockForFailsWhenAPlatformIsMissing(t *testing.T) {
	r := fakeRelease("go1.27.4", true)
	r.Files = r.Files[2:] // drop the first platform's files
	if _, err := lockFor([]release{r}, ""); err == nil {
		t.Fatal("lockFor succeeded without an archive for every platform")
	}
}

func TestLockForRejectsUnknownOrUnstableVersions(t *testing.T) {
	releases := []release{fakeRelease("go1.28rc1", false)}
	for _, v := range []string{"", "go1.28rc1", "go1.99.0"} {
		if _, err := lockFor(releases, v); err == nil {
			t.Errorf("lockFor(%q) succeeded, want error", v)
		}
	}
}
