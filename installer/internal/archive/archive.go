// Package archive unpacks .zip and .tar.gz files. The archives the installer
// handles are checksum-verified before they get here; the checks below are a
// second line of defence against malformed archives: no absolute paths, no
// ".." components, no links that point outside the destination, and limits
// on the number and total size of files.
package archive

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// Limits bound what one archive may unpack.
type Limits struct {
	MaxFiles int
	MaxBytes int64
}

// DefaultLimits fit inference engine builds, including CUDA libraries.
var DefaultLimits = Limits{MaxFiles: 20_000, MaxBytes: 8 << 30}

// ErrUnsafe marks an archive entry that would write outside the destination.
var ErrUnsafe = errors.New("unsafe archive entry")

// ErrTooLarge marks an archive exceeding its Limits.
var ErrTooLarge = errors.New("archive exceeds limits")

// Extract unpacks the archive at file into dest, which must not exist yet.
// The format follows the file name: .zip, .tar.gz or .tgz. After an error
// dest may hold part of the archive; the caller removes it.
func Extract(file, dest string, limits Limits) error {
	if err := os.Mkdir(dest, 0o755); err != nil {
		return err
	}
	x := &extractor{dest: dest, limits: limits}
	name := strings.ToLower(file)
	switch {
	case strings.HasSuffix(name, ".zip"):
		return extractZip(file, x)
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		return extractTarGz(file, x)
	default:
		return fmt.Errorf("unsupported archive format: %s", filepath.Base(file))
	}
}

// extractor writes validated entries below dest and enforces the limits.
type extractor struct {
	dest   string
	limits Limits
	files  int
	bytes  int64
}

// target maps an archive entry name to a path below dest.
func (x *extractor) target(name string) (string, error) {
	clean := path.Clean(strings.TrimSuffix(name, "/"))
	if name == "" || strings.Contains(name, `\`) || path.IsAbs(clean) || clean == ".." ||
		strings.HasPrefix(clean, "../") || filepath.VolumeName(filepath.FromSlash(clean)) != "" {
		return "", fmt.Errorf("%w: %q", ErrUnsafe, name)
	}
	return filepath.Join(x.dest, filepath.FromSlash(clean)), nil
}

func (x *extractor) count(size int64) error {
	x.files++
	x.bytes += size
	if x.files > x.limits.MaxFiles || size < 0 || x.bytes > x.limits.MaxBytes {
		return ErrTooLarge
	}
	return nil
}

func (x *extractor) dir(name string) error {
	target, err := x.target(name)
	if err != nil {
		return err
	}
	return os.MkdirAll(target, 0o755)
}

// file writes one regular file. Only the executable bit of mode is kept.
func (x *extractor) file(name string, mode os.FileMode, size int64, r io.Reader) error {
	if err := x.count(size); err != nil {
		return err
	}
	target, err := x.target(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	// Copy one byte more than declared to detect entries larger than their header.
	written, err := io.Copy(f, io.LimitReader(r, size+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && written != size {
		err = fmt.Errorf("%w: %q is not %d bytes long", ErrUnsafe, name, size)
	}
	return err
}

// symlink creates a relative link that must resolve inside dest. Shared
// libraries in macOS and Linux builds rely on such links.
func (x *extractor) symlink(name, linkTarget string) error {
	if err := x.count(0); err != nil {
		return err
	}
	target, err := x.target(name)
	if err != nil {
		return err
	}
	resolved := path.Join(path.Dir(path.Clean(name)), linkTarget)
	if path.IsAbs(linkTarget) || resolved == ".." || strings.HasPrefix(resolved, "../") {
		return fmt.Errorf("%w: link %q points outside the archive", ErrUnsafe, name)
	}
	if runtime.GOOS == "windows" {
		return fmt.Errorf("%w: links are not supported on Windows (%q)", ErrUnsafe, name)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.Symlink(filepath.FromSlash(linkTarget), target)
}
