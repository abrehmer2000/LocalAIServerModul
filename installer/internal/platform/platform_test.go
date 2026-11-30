package platform

import "testing"

func TestParseRoundTripsEverySupportedPlatform(t *testing.T) {
	for _, want := range Supported() {
		got, err := Parse(want.String())
		if err != nil {
			t.Fatalf("Parse(%q): %v", want, err)
		}
		if got != want {
			t.Errorf("Parse(%q) = %v, want %v", want, got, want)
		}
	}
}

func TestParseRejectsUnknownPlatforms(t *testing.T) {
	for _, s := range []string{"", "linux", "linux-386", "plan9-amd64", "Linux-AMD64"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", s)
		}
	}
}

func TestExecutableAddsExtensionOnlyOnWindows(t *testing.T) {
	cases := map[Platform]string{
		WindowsAMD64: "ki-basis.exe",
		WindowsARM64: "ki-basis.exe",
		LinuxAMD64:   "ki-basis",
		DarwinARM64:  "ki-basis",
	}
	for p, want := range cases {
		if got := p.Executable("ki-basis"); got != want {
			t.Errorf("%v.Executable = %q, want %q", p, got, want)
		}
	}
}

func TestIsSupported(t *testing.T) {
	if !LinuxARM64.IsSupported() {
		t.Error("linux-arm64 should be supported")
	}
	if (Platform{OS: "freebsd", Arch: "amd64"}).IsSupported() {
		t.Error("freebsd-amd64 should not be supported")
	}
}
