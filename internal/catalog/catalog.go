// Package catalog is the hard allowlist of downloadable models. The built-in list is fixed;
// operators may extend it only through a local JSON file (see LoadLocal) that both gateway
// and agent must load. It never claims installation or engine validation.
package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"localaiserver/internal/config"
	"localaiserver/internal/management"
)

// DefaultAlias is the profile alias used when the operator names none.
const DefaultAlias = "gemma-4-26b-a4b"

const (
	// ClassStandard and ClassGross are the catalog model size classes.
	ClassStandard = "standard"
	// ClassGross marks models too large for a standard node.
	ClassGross = "gross"
)

const gib = 1 << 30

const (
	// LocalAlias is the catalog entry for a GGUF file the operator already has on the agent.
	LocalAlias = "local-gguf"
	// LocalRepository is the placeholder repository of locally supplied models; nothing is ever fetched from it.
	LocalRepository = "local/gguf"
	// LocalEmbeddingAlias is the operator-provided embedding GGUF; no built-in embedding model has a verifiable pin.
	LocalEmbeddingAlias = "local-embedding-gguf"
)

// Projector pins the multimodal projector in the model's repository, fetched at the model's commit.
// It is stored as "<model>.mmproj.gguf" next to the model so the agent starts the engine with vision.
type Projector struct {
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

// Profile is one downloadable model with its hardware requirements.
type Profile struct {
	Name                  string `json:"name"`
	Alias                 string `json:"alias"`
	Class                 string `json:"class"` // "standard" | "gross"
	Repository            string `json:"repository"`
	Filename              string `json:"filename"`
	Quantization          string `json:"quantization"`
	Source                string `json:"source"`
	License               string `json:"license"`
	MinRAMBytes           uint64 `json:"min_ram_bytes,omitempty"`            // 0 = no requirement
	MinVRAMBytes          uint64 `json:"min_vram_bytes,omitempty"`           // 0 = no requirement
	RecommendedCtxPerSlot int    `json:"recommended_ctx_per_slot,omitempty"` // 0 = unset, else 512..131072 (engine limit)
	// Commit and SHA256 optionally pin the entry (40 / 64 lowercase hex). Empty = unpinned.
	Commit string `json:"commit,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// Local marks an entry that takes its file from the agent instead of Hugging Face (repository LocalRepository).
	Local bool `json:"local,omitempty"`
	// Embedding marks a model served for /v1/embeddings only; the engine then runs with --embeddings.
	Embedding bool `json:"embedding,omitempty"`
	// MMProj optionally pins the vision projector; nil = the model is text-only unless the operator adds one.
	MMProj *Projector `json:"mmproj,omitempty"`
}

// builtin is the Gemma 4 family in Google's official QAT Q4_0 GGUF repositories.
// MinRAM is deliberately conservative: approximate model file size + about 4 GiB headroom
// (file sizes from public listings, not measured here). An empty Filename means the file is
// discovered when the model is first resolved: the repository must then contain exactly one
// model .gguf (projector files excluded); the result is pinned with commit and SHA-256.
var builtin = []Profile{{
	Name: "Gemma 4 26B A4B", Alias: DefaultAlias, Class: ClassStandard,
	Repository: "google/gemma-4-26B-A4B-it-qat-q4_0-gguf", Filename: "gemma-4-26B_q4_0-it.gguf",
	Quantization: "QAT Q4_0 · GGUF", Source: "https://huggingface.co/google/gemma-4-26B-A4B-it-qat-q4_0-gguf",
	License: "Apache-2.0", MinRAMBytes: 19 * gib, RecommendedCtxPerSlot: 32768,
}, {
	Name: "Gemma 4 E2B", Alias: "gemma-4-e2b", Class: ClassStandard,
	Repository:   "google/gemma-4-E2B-it-qat-q4_0-gguf",
	Quantization: "QAT Q4_0 · GGUF", Source: "https://huggingface.co/google/gemma-4-E2B-it-qat-q4_0-gguf",
	License: "Apache-2.0", MinRAMBytes: 8 * gib, RecommendedCtxPerSlot: 16384,
}, {
	Name: "Gemma 4 E4B", Alias: "gemma-4-e4b", Class: ClassStandard,
	Repository:   "google/gemma-4-E4B-it-qat-q4_0-gguf",
	Quantization: "QAT Q4_0 · GGUF", Source: "https://huggingface.co/google/gemma-4-E4B-it-qat-q4_0-gguf",
	License: "Apache-2.0", MinRAMBytes: 10 * gib, RecommendedCtxPerSlot: 16384,
}, {
	Name: "Gemma 4 12B", Alias: "gemma-4-12b", Class: ClassStandard,
	Repository:   "google/gemma-4-12B-it-qat-q4_0-gguf",
	Quantization: "QAT Q4_0 · GGUF", Source: "https://huggingface.co/google/gemma-4-12B-it-qat-q4_0-gguf",
	License: "Apache-2.0", MinRAMBytes: 12 * gib, RecommendedCtxPerSlot: 32768,
}, {
	// Dense 31B: every token uses all weights, so it needs a GPU to be practical.
	Name: "Gemma 4 31B", Alias: "gemma-4-31b", Class: ClassGross,
	Repository:   "google/gemma-4-31B-it-qat-q4_0-gguf",
	Quantization: "QAT Q4_0 · GGUF", Source: "https://huggingface.co/google/gemma-4-31B-it-qat-q4_0-gguf",
	License: "Apache-2.0", MinRAMBytes: 22 * gib, MinVRAMBytes: 20 * gib, RecommendedCtxPerSlot: 32768,
}, {
	// No download: the agent reports the hash of its own file and the operator approves it.
	Name: "Eigene GGUF-Datei", Alias: LocalAlias, Class: ClassStandard, Repository: LocalRepository,
	Quantization: "GGUF", Source: "local", License: "Betreiber", Local: true,
}, {
	Name: "Eigene Embedding-GGUF-Datei", Alias: LocalEmbeddingAlias, Class: ClassStandard, Repository: LocalRepository,
	Quantization: "GGUF", Source: "local", License: "Betreiber", Local: true, Embedding: true,
}}

var (
	mu    sync.RWMutex
	local []Profile
	hub   []Profile // open-library entries the operator approved in the dashboard (see hub.go)
)

var (
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	filePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+\.gguf$`)
)

// List returns built-in entries followed by loaded local entries.
func List() []Profile {
	mu.RLock()
	defer mu.RUnlock()
	out := append([]Profile(nil), builtin...)
	out = append(out, local...)
	return append(out, hub...)
}

// Lookup finds an entry by alias.
func Lookup(alias string) (Profile, bool) {
	for _, p := range List() {
		if p.Alias == alias {
			return p, true
		}
	}
	return Profile{}, false
}

// Default returns the built-in default entry.
func Default() Profile { return builtin[0] }

func validProfile(p Profile) error {
	switch {
	case p.Name == "" || len(p.Name) > 100:
		return errors.New("name")
	case !config.ValidID(p.Alias):
		return errors.New("alias")
	case p.Class != ClassStandard && p.Class != ClassGross:
		return errors.New("class")
	case !repoPattern.MatchString(p.Repository) || strings.Contains(p.Repository, ".."):
		return errors.New("repository")
	case !filePattern.MatchString(p.Filename) || strings.Contains(p.Filename, ".."):
		return errors.New("filename")
	case strings.TrimSpace(p.License) == "" || len(p.License) > 100:
		return errors.New("license")
	case p.MinRAMBytes > 1<<50 || p.MinVRAMBytes > 1<<50:
		return errors.New("requirements")
	case p.RecommendedCtxPerSlot != 0 &&
		(p.RecommendedCtxPerSlot < management.MinCtxPerSlot || p.RecommendedCtxPerSlot > management.MaxCtxPerSlot):
		return errors.New("recommended_ctx_per_slot")
	case p.Commit != "" && !commitPattern.MatchString(p.Commit):
		return errors.New("commit (40 lowercase hex)")
	case p.SHA256 != "" && !hashPattern.MatchString(p.SHA256):
		return errors.New("sha256 (64 lowercase hex)")
	case p.MMProj != nil && (!filePattern.MatchString(p.MMProj.Filename) || !hashPattern.MatchString(p.MMProj.SHA256) ||
		p.MMProj.Size <= 0 || p.MMProj.Size >= 100<<30):
		return errors.New("mmproj (filename, 64 lowercase hex sha256, size)")
	}
	return nil
}

// LoadLocal replaces the operator-approved entries with those in a JSON array file; a missing
// file means no local entries. Entries are validated strictly; any invalid entry rejects the
// whole file and keeps the previous entries.
func LoadLocal(path string) error {
	pre, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return setLocal(nil)
	}
	if err != nil {
		return err
	}
	// The symlink check applies everywhere (Lstat reports symlinks on Windows too); mode/owner checks are Unix-only.
	if pre.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("catalog %s: is a symlink; use the real file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := checkFile(f, pre, path); err != nil {
		return fmt.Errorf("catalog %s: %w", path, err)
	}
	dec := json.NewDecoder(io.LimitReader(f, 1<<20))
	dec.DisallowUnknownFields()
	var in []Profile
	if err = dec.Decode(&in); err != nil {
		return fmt.Errorf("catalog %s: %w", path, err)
	}
	return setLocal(in)
}

// setLocal replaces the operator entries: the file is the complete local extension, so
// loading it again (or loading a missing file) never accumulates stale entries. On a
// validation error the previous entries stay in place.
func setLocal(in []Profile) error {
	mu.Lock()
	defer mu.Unlock()
	seen := map[string]bool{}
	for _, p := range builtin {
		seen[p.Alias] = true
	}
	for _, p := range hub {
		seen[p.Alias] = true
	}
	for _, p := range in {
		// A local entry (file from the agent, approved by hash) must not point at any download repository.
		if p.Local && p.Repository != LocalRepository {
			return fmt.Errorf("catalog entry %q: invalid local", p.Alias)
		}
		if err := validProfile(p); err != nil {
			return fmt.Errorf("catalog entry %q: invalid %v", p.Alias, err)
		}
		if seen[p.Alias] {
			return fmt.Errorf("catalog entry %q: duplicate alias", p.Alias)
		}
		seen[p.Alias] = true
	}
	local = in
	return nil
}

// checkFile hardens the catalog file (Unix only): it extends the download allowlist, so it must
// not be tamperable by other local users. pre is the Lstat taken before opening; SameFile
// against the opened handle closes the swap window (TOCTOU).
func checkFile(f *os.File, pre os.FileInfo, path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(pre, info) {
		return errors.New("file changed while opening")
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("file is group- or world-writable (mode %04o); run chmod go-w", info.Mode().Perm())
	}
	if err := ownerOK(info, "file"); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	di, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if di.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("parent directory %s is group- or world-writable (mode %04o); run chmod go-w", dir, di.Mode().Perm())
	}
	return ownerOK(di, "parent directory "+dir)
}
