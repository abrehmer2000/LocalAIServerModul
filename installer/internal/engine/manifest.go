// Package engine installs llama-server from llama.cpp, the inference engine
// the KI-Basis core runs models with. Builds come from the official
// llama.cpp releases and are pinned, with size and SHA-256, in manifest.json.
package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"localaiserver/installer/internal/platform"
)

// Accelerator names the hardware a build computes on.
type Accelerator string

const (
	CPU    Accelerator = "cpu"
	Metal  Accelerator = "metal"
	CUDA   Accelerator = "cuda"
	Vulkan Accelerator = "vulkan"
)

// ReleaseBase is the only place archives may come from.
const ReleaseBase = "https://github.com/ggml-org/llama.cpp/releases/download/"

// Archive is one release file.
type Archive struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// FileName is the last path element of the archive URL.
func (a Archive) FileName() string {
	u, err := url.Parse(a.URL)
	if err != nil {
		return ""
	}
	return path.Base(u.Path)
}

// Variant is one build for one platform. The first archive contains
// llama-server; further archives add libraries (e.g. the CUDA runtime).
type Variant struct {
	ID          string      `json:"id"`
	Platform    string      `json:"platform"`
	Accelerator Accelerator `json:"accelerator"`
	Archives    []Archive   `json:"archives"`
}

// Manifest pins one llama.cpp release.
type Manifest struct {
	Release  string    `json:"release"` // release tag, e.g. "b6500"
	License  string    `json:"license"`
	Variants []Variant `json:"variants"`
}

var (
	releasePattern  = regexp.MustCompile(`^b[0-9]+$`)
	checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// IsReleaseTag reports whether tag names a numbered llama.cpp build such as
// "b6500". The repository also publishes other releases (e.g. nightly
// markers) that contain no engine builds.
func IsReleaseTag(tag string) bool {
	return releasePattern.MatchString(tag)
}

// Parse decodes and validates a manifest; unknown fields are an error so
// that a typo cannot silently drop a value.
func Parse(data []byte) (Manifest, error) {
	var m Manifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("engine manifest: %w", err)
	}
	return m, m.Validate()
}

// Validate checks every value the installer relies on.
func (m Manifest) Validate() error {
	if !IsReleaseTag(m.Release) {
		return fmt.Errorf("engine manifest: release %q is not a llama.cpp build tag", m.Release)
	}
	if m.License == "" {
		return errors.New("engine manifest: license missing")
	}
	if len(m.Variants) == 0 {
		return errors.New("engine manifest: no variants")
	}
	seen := map[string]bool{}
	for _, v := range m.Variants {
		if seen[v.ID] {
			return fmt.Errorf("engine manifest: duplicate variant %q", v.ID)
		}
		seen[v.ID] = true
		if err := v.validate(m.Release); err != nil {
			return fmt.Errorf("engine manifest: variant %q: %w", v.ID, err)
		}
	}
	return nil
}

func (v Variant) validate(release string) error {
	if v.ID == "" {
		return errors.New("id missing")
	}
	if _, err := platform.Parse(v.Platform); err != nil {
		return err
	}
	switch v.Accelerator {
	case CPU, Metal, CUDA, Vulkan:
	default:
		return fmt.Errorf("unknown accelerator %q", v.Accelerator)
	}
	if len(v.Archives) == 0 {
		return errors.New("no archives")
	}
	for _, a := range v.Archives {
		if !strings.HasPrefix(a.URL, ReleaseBase+release+"/") || strings.Count(strings.TrimPrefix(a.URL, ReleaseBase+release+"/"), "/") != 0 {
			return fmt.Errorf("archive %q is not a file of release %s", a.URL, release)
		}
		if !checksumPattern.MatchString(a.SHA256) || a.Size <= 0 {
			return fmt.Errorf("archive %s: checksum or size missing", a.FileName())
		}
	}
	return nil
}
