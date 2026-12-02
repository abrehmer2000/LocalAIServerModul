package runtimes

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"os"
	archivepath "path"
	"path/filepath"
	"strings"
)

const (
	extractLimit int64 = 2 << 30
	maxEntries         = 4096
)

// extractor tracks the shared size and entry budget of one archive.
type extractor struct {
	dir     string
	total   int64
	entries int
}

// Extract unpacks an operator-selected runtime archive (zip or tar.gz) into dir and returns the llama-server
// path. It rejects traversal, absolute and drive-qualified names, links escaping the archive and oversized archives.
func Extract(archive, dir string) (binary string, err error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	f.Close()
	x := &extractor{dir: dir}
	if z, e := zip.OpenReader(archive); e == nil {
		defer z.Close()
		err = x.extractZip(z)
	} else {
		err = x.extractTarGz(archive)
	}
	if err != nil {
		return "", err
	}
	return findBinary(dir)
}

func (x *extractor) extractZip(z *zip.ReadCloser) error {
	for _, entry := range z.File {
		if entry.UncompressedSize64 > uint64(extractLimit) {
			return errors.New("runtime_archive_too_large")
		}
		r, err := entry.Open()
		if err != nil {
			return err
		}
		err = x.write(entry.Name, entry.Mode(), r, int64(entry.UncompressedSize64))
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type archiveLink struct{ name, target string }

func (x *extractor) extractTarGz(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return errors.New("runtime_archive_format")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	// Official Unix archives may contain relative library symlinks. Copy their targets only after all
	// regular files exist; never materialize filesystem links.
	var links []archiveLink
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeSymlink:
			l, err := checkLink(h, len(links))
			if err != nil {
				return err
			}
			links = append(links, l)
		case tar.TypeReg, tar.TypeDir:
			if err = x.write(h.Name, h.FileInfo().Mode(), tr, h.Size); err != nil {
				return err
			}
		default:
			return errors.New("unsafe_runtime_archive")
		}
	}
	return x.resolveLinks(links)
}

// checkLink validates a symlink entry and returns the in-archive file it must be copied from.
func checkLink(h *tar.Header, have int) (archiveLink, error) {
	if have >= maxEntries || strings.ContainsAny(h.Name+h.Linkname, "\\:") ||
		archivepath.IsAbs(h.Name) || archivepath.IsAbs(h.Linkname) {
		return archiveLink{}, errors.New("unsafe_runtime_archive")
	}
	target := archivepath.Clean(archivepath.Join(archivepath.Dir(h.Name), h.Linkname))
	name := archivepath.Clean(h.Name)
	if escapes(target) || escapes(name) {
		return archiveLink{}, errors.New("unsafe_runtime_archive")
	}
	return archiveLink{name, target}, nil
}

func escapes(p string) bool { return p == ".." || strings.HasPrefix(p, "../") }

// resolveLinks copies link targets as regular files; links may point at other links, so it iterates.
func (x *extractor) resolveLinks(links []archiveLink) error {
	for len(links) > 0 {
		var pending []archiveLink
		for _, l := range links {
			done, err := x.copyLink(l)
			if err != nil {
				return err
			}
			if !done {
				pending = append(pending, l)
			}
		}
		if len(pending) == len(links) {
			return errors.New("runtime_archive_unresolved_link")
		}
		links = pending
	}
	return nil
}

// copyLink reports false when the target does not exist yet.
func (x *extractor) copyLink(l archiveLink) (bool, error) {
	r, err := os.Open(filepath.Join(x.dir, filepath.FromSlash(l.target)))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer r.Close()
	info, err := r.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false, errors.New("unsafe_runtime_archive")
	}
	return true, x.write(l.name, 0700, r, info.Size())
}

// write enforces the entry/size budget, validates the name and creates one directory or file.
func (x *extractor) write(name string, mode os.FileMode, reader io.Reader, size int64) error {
	x.entries++
	if x.entries > maxEntries || size < 0 || x.total+size > extractLimit {
		return errors.New("runtime_archive_too_large")
	}
	x.total += size
	dest, err := x.destination(name)
	if err != nil {
		return err
	}
	if mode.IsDir() {
		return os.MkdirAll(dest, 0700)
	}
	if !mode.IsRegular() {
		return errors.New("runtime_archive_links_not_supported")
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	// O_EXCL: never write through a pre-existing file or link.
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, reader, size)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// destination maps an archive name below the target directory or rejects it.
func (x *extractor) destination(name string) (string, error) {
	if strings.Contains(name, "\\") || strings.Contains(name, ":") || strings.HasPrefix(name, "/") {
		return "", errors.New("unsafe_runtime_archive")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("unsafe_runtime_archive")
	}
	return filepath.Join(x.dir, clean), nil
}

func findBinary(dir string) (string, error) {
	var binary string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && (d.Name() == "llama-server" || d.Name() == "llama-server.exe") {
			if binary != "" {
				return errors.New("runtime_archive_ambiguous")
			}
			binary = path
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if binary == "" {
		return "", errors.New("engine_binary_not_found")
	}
	return binary, nil
}
