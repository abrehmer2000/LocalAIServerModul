package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	archivepath "path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"localaiserver/internal/agent"
)

const runtimeLimit int64 = 2 << 30

// extractRuntime accepts operator-selected runtime archives, never model plans or
// remote executable URLs. Reject links and traversal; unpack into a new directory.
func extractRuntime(file, directory string) (string, error) {
	var total int64
	entries := 0
	write := func(name string, mode os.FileMode, reader io.Reader, size int64) error {
		entries++
		if entries > 4096 || size < 0 || total+size > runtimeLimit {
			return errors.New("runtime_archive_too_large")
		}
		total += size
		if strings.Contains(name, "\\") || strings.Contains(name, ":") || strings.HasPrefix(name, "/") {
			return errors.New("unsafe_runtime_archive")
		}
		clean := filepath.Clean(filepath.FromSlash(name))
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return errors.New("unsafe_runtime_archive")
		}
		dest := filepath.Join(directory, clean)
		if mode.IsDir() {
			return os.MkdirAll(dest, 0700)
		}
		if !mode.IsRegular() {
			return errors.New("runtime_archive_links_not_supported")
		}
		if e := os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
			return e
		}
		f, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			return e
		}
		_, e = io.CopyN(f, reader, size)
		closeErr := f.Close()
		if e != nil {
			return e
		}
		return closeErr
	}
	f, e := os.Open(file)
	if e != nil {
		return "", e
	}
	f.Close()
	z, e := zip.OpenReader(file)
	if e == nil {
		defer z.Close()
		for _, entry := range z.File {
			if entry.UncompressedSize64 > uint64(runtimeLimit) {
				return "", errors.New("runtime_archive_too_large")
			}
			r, e := entry.Open()
			if e != nil {
				return "", e
			}
			e = write(entry.Name, entry.Mode(), r, int64(entry.UncompressedSize64))
			r.Close()
			if e != nil {
				return "", e
			}
		}
	} else {
		f, e := os.Open(file)
		if e != nil {
			return "", e
		}
		defer f.Close()
		gz, e := gzip.NewReader(f)
		if e != nil {
			return "", errors.New("runtime_archive_format")
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		// Official Unix archives may contain relative library symlinks. Copy their
		// targets only after all regular files exist; never materialize filesystem links.
		type link struct{ name, target string }
		var links []link
		for {
			h, e := tr.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", e
			}
			if h.Typeflag == tar.TypeSymlink {
				if len(links) >= 4096 || strings.ContainsAny(h.Name+h.Linkname, "\\:") || archivepath.IsAbs(h.Name) || archivepath.IsAbs(h.Linkname) {
					return "", errors.New("unsafe_runtime_archive")
				}
				target := archivepath.Clean(archivepath.Join(archivepath.Dir(h.Name), h.Linkname))
				name := archivepath.Clean(h.Name)
				if target == ".." || strings.HasPrefix(target, "../") || name == ".." || strings.HasPrefix(name, "../") {
					return "", errors.New("unsafe_runtime_archive")
				}
				links = append(links, link{name, target})
				continue
			}
			if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
				return "", errors.New("unsafe_runtime_archive")
			}
			if e = write(h.Name, h.FileInfo().Mode(), tr, h.Size); e != nil {
				return "", e
			}
		}
		for len(links) > 0 {
			var pending []link
			progress := false
			for _, l := range links {
				r, e := os.Open(filepath.Join(directory, filepath.FromSlash(l.target)))
				if os.IsNotExist(e) {
					pending = append(pending, l)
					continue
				}
				if e != nil {
					return "", e
				}
				info, e := r.Stat()
				if e != nil || !info.Mode().IsRegular() {
					r.Close()
					return "", errors.New("unsafe_runtime_archive")
				}
				e = write(l.name, 0700, r, info.Size())
				r.Close()
				if e != nil {
					return "", e
				}
				progress = true
			}
			if !progress {
				return "", errors.New("runtime_archive_unresolved_link")
			}
			links = pending
		}
	}
	var binary string
	e = filepath.WalkDir(directory, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() && (d.Name() == "llama-server" || d.Name() == "llama-server.exe") {
			if binary != "" {
				return errors.New("runtime_archive_ambiguous")
			}
			binary = path
		}
		return nil
	})
	if e != nil {
		return "", e
	}
	if binary == "" {
		return "", errors.New("engine_binary_not_found")
	}
	return binary, nil
}

func (a *localAgent) importRuntime(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Never replace a running engine's libraries. New packages are private and
	// versioned; settings select them only after a successful launch probe.
	stage, e := os.MkdirTemp(a.dir, "runtime-")
	if e != nil {
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
		return
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(stage)
		}
	}()
	f, e := os.CreateTemp(a.dir, ".runtime-upload-")
	if e != nil {
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
		return
	}
	name := f.Name()
	defer os.Remove(name)
	_, e = io.Copy(f, http.MaxBytesReader(w, r.Body, 1<<30))
	ce := f.Close()
	if e != nil || ce != nil {
		writeLocalJSON(w, 400, map[string]string{"error": "runtime_upload_failed"})
		return
	}
	binary, e := extractRuntime(name, stage)
	if e != nil {
		writeLocalJSON(w, 400, map[string]string{"error": "runtime_archive_invalid"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Env = agent.RuntimeEnvironment(binary)
	// llama-server prints its version banner on stderr (older builds: stdout).
	out, e := cmd.CombinedOutput()
	if e != nil {
		writeLocalJSON(w, 400, map[string]string{"error": "runtime_incompatible"})
		return
	}
	build, semver, ok := parseLlamaVersion(string(out))
	switch {
	case !ok:
		// Custom or patched builds may print no parsable version. Do not block
		// operators; the launch probe still catches unsupported flags.
		log.Printf("warning: llama-server version not recognised; minimum %s not enforced", minLlamaDisplay)
	case !meetsMinimum(build, semver):
		writeLocalJSON(w, 400, map[string]string{
			"error":   "runtime_too_old",
			"message": "Die llama.cpp-Laufzeit ist zu alt. Mindestens " + minLlamaDisplay + " ist erforderlich (--fit, -fa on, --kv-unified, --jinja, --metrics, --n-cpu-moe, /v1/messages).",
		})
		return
	}
	keep = true
	writeLocalJSON(w, 201, map[string]string{"binary": binary})
}

// Minimum llama.cpp for the launch flags `--fit on|off`, `-fa on`,
// `--kv-unified`, `--cache-type-k/v q8_0`, `--jinja`, `--metrics`,
// `--n-cpu-moe` and the Anthropic-compatible /v1/messages endpoint.
//
// VERIFIED (tools/server/README.md on master): all flags and /v1/messages exist.
// VERIFIED: Anthropic /v1/messages thinking blocks and llama-fit-params fixes
// were merged by Jan 2026, so the features predate that.
// ASSUMED (GitHub releases API was not reachable, PR-to-build mapping not
// checked): build b8000 is safely newer than all of them. Lower it only after
// testing an older build. Releases with semantic versions (v1.0.0, Nov 2026)
// postdate every b-number and therefore always satisfy the minimum.
const (
	minLlamaBuild   = 8000
	minLlamaDisplay = "llama.cpp b8000 (bzw. Version 1.0.0 oder neuer)"
)

var (
	llamaSemverRe = regexp.MustCompile(`version:\s*v?(\d+)\.(\d+)\.(\d+)`)
	llamaBuildRe  = regexp.MustCompile(`version:\s*b?(\d+)\b`)
)

// parseLlamaVersion reads `llama-server --version` output such as
// "version: 7867 (abc1234)" or "version: 1.0.0 (abc1234)". ok is false when
// neither form is found. Exactly one of build/semver is set.
func parseLlamaVersion(output string) (build int, semver [3]int, ok bool) {
	if m := llamaSemverRe.FindStringSubmatch(output); m != nil {
		for i := range semver {
			n, err := strconv.Atoi(m[i+1])
			if err != nil {
				return 0, [3]int{}, false
			}
			semver[i] = n
		}
		return 0, semver, true
	}
	if m := llamaBuildRe.FindStringSubmatch(output); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return 0, [3]int{}, false
		}
		return n, [3]int{}, true
	}
	return 0, [3]int{}, false
}

// meetsMinimum reports whether a parsed version satisfies the minimum. Any
// semantic version (>= 1.0.0) is newer than every b-number build.
func meetsMinimum(build int, semver [3]int) bool {
	if semver != ([3]int{}) {
		return semver[0] >= 1
	}
	return build >= minLlamaBuild
}
