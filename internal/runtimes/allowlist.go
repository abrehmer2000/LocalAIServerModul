package runtimes

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sync"
)

// MaxDownloadBytes caps one pinned archive; larger entries are rejected when the allowlist loads.
const MaxDownloadBytes int64 = 1 << 30

// DownloadHosts returns the only hosts a runtime download may contact or be redirected to.
func DownloadHosts() []string {
	return []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}
}

// Archive is one pinned, hash-verified download.
type Archive struct {
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Entry is one pinned official llama.cpp build for a platform and backend.
type Entry struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Backend string `json:"backend"`
	Archive
	// Binary is the llama-server file name inside the unpacked archive.
	Binary string `json:"binary"`
	// Extra holds companion archives unpacked next to the main one (the Windows CUDA runtime DLLs).
	Extra []Archive `json:"extra,omitempty"`
}

// Allowlist is the set of runtimes an agent may download automatically.
type Allowlist struct {
	Version string  `json:"version"`
	Entries []Entry `json:"entries"`
}

//go:embed allowlist.json
var embeddedAllowlist []byte

var (
	defaultOnce sync.Once
	defaultList Allowlist
	defaultErr  error
)

// Default returns the allowlist compiled into the binary.
func Default() (Allowlist, error) {
	defaultOnce.Do(func() { defaultList, defaultErr = ParseAllowlist(embeddedAllowlist) })
	return defaultList, defaultErr
}

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ParseAllowlist decodes and validates an allowlist: https URLs on DownloadHosts, SHA-256 and a bounded size on every archive.
func ParseAllowlist(data []byte) (Allowlist, error) {
	var l Allowlist
	if err := json.Unmarshal(data, &l); err != nil {
		return Allowlist{}, fmt.Errorf("parse runtime allowlist: %w", err)
	}
	seen := map[string]bool{}
	for _, e := range l.Entries {
		if e.ID == "" || e.Binary == "" || seen[e.ID] {
			return Allowlist{}, errors.New("runtime allowlist: bad or duplicate entry id")
		}
		seen[e.ID] = true
		for _, a := range append([]Archive{e.Archive}, e.Extra...) {
			if err := a.validate(); err != nil {
				return Allowlist{}, fmt.Errorf("runtime allowlist entry %s: %w", e.ID, err)
			}
		}
	}
	return l, nil
}

func (a Archive) validate() error {
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || !HostAllowed(u.Hostname()) {
		return errors.New("url must be https on an allowed host")
	}
	if a.Size <= 0 || a.Size > MaxDownloadBytes || !sha256Re.MatchString(a.SHA256) {
		return errors.New("size or sha256 invalid")
	}
	return nil
}

// HostAllowed reports whether host is one of DownloadHosts().
func HostAllowed(host string) bool {
	for _, h := range DownloadHosts() {
		if h == host {
			return true
		}
	}
	return false
}
