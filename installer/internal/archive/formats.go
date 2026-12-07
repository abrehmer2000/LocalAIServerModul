package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
)

func extractZip(file string, x *extractor) error {
	r, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, entry := range r.File {
		if err := zipEntry(entry, x); err != nil {
			return err
		}
	}
	return nil
}

func zipEntry(entry *zip.File, x *extractor) error {
	mode := entry.Mode()
	if mode.IsDir() {
		return x.dir(entry.Name)
	}
	if mode&os.ModeSymlink == 0 && !mode.IsRegular() {
		return fmt.Errorf("%w: %q has unsupported type %s", ErrUnsafe, entry.Name, mode.Type())
	}
	size := int64(entry.UncompressedSize64)
	if size < 0 || entry.UncompressedSize64 > uint64(x.limits.MaxBytes) {
		return ErrTooLarge
	}
	rc, err := entry.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	if mode&os.ModeSymlink != 0 {
		// A zip stores a link as a small file containing the link target.
		target, err := io.ReadAll(io.LimitReader(rc, 4096))
		if err != nil {
			return err
		}
		return x.symlink(entry.Name, string(target))
	}
	return x.file(entry.Name, mode, size, rc)
}

func extractTarGz(file string, x *extractor) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tarEntry(header, tr, x); err != nil {
			return err
		}
	}
}

func tarEntry(h *tar.Header, r io.Reader, x *extractor) error {
	switch h.Typeflag {
	case tar.TypeDir:
		return x.dir(h.Name)
	case tar.TypeReg:
		return x.file(h.Name, os.FileMode(h.Mode), h.Size, r)
	case tar.TypeSymlink:
		return x.symlink(h.Name, h.Linkname)
	case tar.TypeXGlobalHeader:
		return nil // metadata written by git archive and some tar tools
	default:
		return fmt.Errorf("%w: %q has unsupported type %q", ErrUnsafe, h.Name, h.Typeflag)
	}
}
