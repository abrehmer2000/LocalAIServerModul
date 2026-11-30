// Package toolchainlock reads and writes bootstrap/toolchain.txt, the file that
// pins the exact Go release (download source, archive names and SHA-256
// checksums) the bootstrap scripts use to build KI-Basis on a user's computer.
//
// The format is deliberately line based instead of JSON: the POSIX shell and
// PowerShell bootstrap scripts must parse it without extra tools.
//
//	# comment
//	source https://go.dev/dl/
//	version go1.27.4
//	darwin-arm64 go1.27.4.darwin-arm64.tar.gz <sha256>
package toolchainlock

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"localaiserver/installer/internal/platform"
)

// Archive is one downloadable Go distribution.
type Archive struct {
	Platform platform.Platform
	Filename string
	SHA256   string
}

// Lock pins one Go release for every supported platform.
type Lock struct {
	Source   string // base URL; Filename is appended to it
	Version  string // e.g. "go1.27.4"
	Archives []Archive
}

var (
	versionPattern  = regexp.MustCompile(`^go1\.[0-9]+\.[0-9]+$`)
	checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Archive returns the archive pinned for p.
func (l Lock) Archive(p platform.Platform) (Archive, bool) {
	for _, a := range l.Archives {
		if a.Platform == p {
			return a, true
		}
	}
	return Archive{}, false
}

// Validate checks that the lock is complete and that every value has the
// shape the bootstrap scripts rely on. A valid lock covers exactly the
// platforms in platform.Supported.
func (l Lock) Validate() error {
	if !strings.HasPrefix(l.Source, "https://") || !strings.HasSuffix(l.Source, "/") {
		return fmt.Errorf("source %q must be an https URL ending in /", l.Source)
	}
	if !versionPattern.MatchString(l.Version) {
		return fmt.Errorf("version %q is not a stable Go release such as go1.27.4", l.Version)
	}
	if len(l.Archives) != len(platform.Supported()) {
		return fmt.Errorf("lock has %d archives, want one per supported platform (%d)", len(l.Archives), len(platform.Supported()))
	}
	for _, p := range platform.Supported() {
		a, ok := l.Archive(p)
		if !ok {
			return fmt.Errorf("no archive for %s", p)
		}
		if err := a.validate(l.Version); err != nil {
			return err
		}
	}
	return nil
}

func (a Archive) validate(version string) error {
	extension := ".tar.gz"
	if a.Platform.OS == "windows" {
		extension = ".zip"
	}
	if want := version + "." + a.Platform.String() + extension; a.Filename != want {
		return fmt.Errorf("%s: archive %q, want %q", a.Platform, a.Filename, want)
	}
	if !checksumPattern.MatchString(a.SHA256) {
		return fmt.Errorf("%s: checksum %q is not 64 lowercase hex digits", a.Platform, a.SHA256)
	}
	return nil
}

// Parse reads a lock file and validates it.
func Parse(r io.Reader) (Lock, error) {
	var l Lock
	scanner := bufio.NewScanner(r)
	for line := 1; scanner.Scan(); line++ {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if err := l.apply(fields); err != nil {
			return Lock{}, fmt.Errorf("line %d: %w", line, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return Lock{}, err
	}
	return l, l.Validate()
}

func (l *Lock) apply(fields []string) error {
	switch key := fields[0]; key {
	case "source", "version":
		if len(fields) != 2 {
			return fmt.Errorf("%s needs exactly one value", key)
		}
		target := &l.Source
		if key == "version" {
			target = &l.Version
		}
		if *target != "" {
			return fmt.Errorf("duplicate %s", key)
		}
		*target = fields[1]
	default:
		p, err := platform.Parse(key)
		if err != nil {
			return err
		}
		if len(fields) != 3 {
			return errors.New("archive lines need platform, file name and checksum")
		}
		if _, exists := l.Archive(p); exists {
			return fmt.Errorf("duplicate archive for %s", p)
		}
		l.Archives = append(l.Archives, Archive{Platform: p, Filename: fields[1], SHA256: fields[2]})
	}
	return nil
}

const header = `# Pinned Go toolchain used by the bootstrap scripts to build KI-Basis on the
# user's computer. Generated from the official release list - do not edit by
# hand. To move to another release run, inside the installer directory:
#
#   go run ./tools/pintoolchain -version go1.X.Y
#
`

// Write validates l and writes it in the canonical order of platform.Supported.
func (l Lock) Write(w io.Writer) error {
	if err := l.Validate(); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(header)
	fmt.Fprintf(&b, "source %s\nversion %s\n", l.Source, l.Version)
	for _, p := range platform.Supported() {
		a, _ := l.Archive(p)
		fmt.Fprintf(&b, "%s %s %s\n", p, a.Filename, a.SHA256)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
