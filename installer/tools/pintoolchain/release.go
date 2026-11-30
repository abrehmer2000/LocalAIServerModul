package main

import (
	"fmt"

	"localaiserver/installer/internal/platform"
	"localaiserver/installer/internal/toolchainlock"
)

// downloadBase is where go.dev serves the files listed in the release index.
const downloadBase = "https://go.dev/dl/"

// release mirrors the parts of https://go.dev/dl/?mode=json that we use.
type release struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
	Files   []file `json:"files"`
}

type file struct {
	Filename string `json:"filename"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	SHA256   string `json:"sha256"`
	Kind     string `json:"kind"`
}

// lockFor builds a lock for version, or for the newest stable release when
// version is empty. The index lists releases newest first.
func lockFor(releases []release, version string) (toolchainlock.Lock, error) {
	for _, r := range releases {
		if !r.Stable || (version != "" && r.Version != version) {
			continue
		}
		lock := toolchainlock.Lock{Source: downloadBase, Version: r.Version}
		for _, p := range platform.Supported() {
			f, ok := r.archiveFor(p)
			if !ok {
				return toolchainlock.Lock{}, fmt.Errorf("%s has no archive for %s", r.Version, p)
			}
			lock.Archives = append(lock.Archives, toolchainlock.Archive{Platform: p, Filename: f.Filename, SHA256: f.SHA256})
		}
		return lock, lock.Validate()
	}
	if version == "" {
		return toolchainlock.Lock{}, fmt.Errorf("release index lists no stable release")
	}
	return toolchainlock.Lock{}, fmt.Errorf("release index has no stable release %q", version)
}

func (r release) archiveFor(p platform.Platform) (file, bool) {
	for _, f := range r.Files {
		if f.Kind == "archive" && f.OS == p.OS && f.Arch == p.Arch {
			return f, true
		}
	}
	return file{}, false
}
