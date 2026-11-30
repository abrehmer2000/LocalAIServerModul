package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"localaiserver/installer/internal/archive"
	"localaiserver/installer/internal/download"
)

// ErrNoBuild means the manifest has no build for this computer.
var ErrNoBuild = errors.New("no engine build for this computer")

// Installer downloads, unpacks and checks engine builds.
type Installer struct {
	Client   *http.Client
	CacheDir string // downloads and temporary files; removed by the caller later
	// Progress, if set, receives the download state of the variant being tried.
	Progress func(v Variant, received, total int64)
}

// Installed describes the build that was put in place.
type Installed struct {
	Variant Variant
	Version string // first line of "llama-server --version"
}

// Install tries the candidates in order and puts the first build that starts
// into target, replacing what was there. The core finds the engine at
// <program directory>/runtime/llama-server.
func (in Installer) Install(ctx context.Context, candidates []Variant, target string) (Installed, error) {
	if len(candidates) == 0 {
		return Installed{}, ErrNoBuild
	}
	var failures []error
	for _, v := range candidates {
		version, err := in.installVariant(ctx, v, target)
		if err == nil {
			return Installed{Variant: v, Version: version}, nil
		}
		if ctx.Err() != nil {
			return Installed{}, ctx.Err()
		}
		failures = append(failures, fmt.Errorf("%s: %w", v.ID, err))
	}
	return Installed{}, errors.Join(failures...)
}

func (in Installer) installVariant(ctx context.Context, v Variant, target string) (string, error) {
	work := filepath.Join(in.CacheDir, "engine-"+v.ID)
	if err := os.RemoveAll(work); err != nil {
		return "", err
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(work)

	unpacked, err := in.fetchAndUnpack(ctx, v, work)
	if err != nil {
		return "", err
	}
	serverDir, err := assemble(unpacked)
	if err != nil {
		return "", err
	}
	version, err := checkVersion(ctx, serverDir)
	if err != nil {
		return "", err
	}
	if err := os.RemoveAll(target); err != nil {
		return "", err
	}
	return version, os.Rename(serverDir, target)
}

// fetchAndUnpack returns one directory per archive, in manifest order.
func (in Installer) fetchAndUnpack(ctx context.Context, v Variant, work string) ([]string, error) {
	downloads := filepath.Join(in.CacheDir, "downloads")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		return nil, err
	}
	var total, done int64
	for _, a := range v.Archives {
		total += a.Size
	}
	dirs := make([]string, len(v.Archives))
	for i, a := range v.Archives {
		file := filepath.Join(downloads, a.FileName())
		offset := done
		err := in.ensureDownloaded(ctx, a, file, func(received int64) {
			if in.Progress != nil {
				in.Progress(v, offset+received, total)
			}
		})
		if err != nil {
			return nil, err
		}
		done += a.Size
		dirs[i] = filepath.Join(work, strconv.Itoa(i))
		if err := archive.Extract(file, dirs[i], archive.DefaultLimits); err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", a.FileName(), err)
		}
	}
	return dirs, nil
}

// ensureDownloaded reuses a verified earlier download, e.g. when a GPU build
// failed and the installer retries later, and downloads otherwise.
func (in Installer) ensureDownloaded(ctx context.Context, a Archive, file string, progress download.Progress) error {
	want := download.Expected{SHA256: a.SHA256, Size: a.Size}
	if download.Verify(file, want) == nil {
		progress(a.Size)
		return nil
	}
	return download.File(ctx, in.Client, a.URL, file, want, progress)
}
