package install

import (
	"fmt"
	"os"
	"path/filepath"
)

// Installed reports whether l holds a complete installation.
func Installed(l Layout) bool {
	_, err := os.Stat(l.RecordPath())
	return err == nil
}

// RemovePrograms deletes the program directory (or bundle) and any leftover
// of an interrupted installation next to it.
func RemovePrograms(l Layout) error {
	for _, dir := range []string{l.Root + ".new", l.Root + ".previous"} {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	if err := removeRoot(l.Root); err != nil {
		return fmt.Errorf("%w: %v", ErrInUse, err)
	}
	return nil
}

// RemoveData deletes keys, audit log and models. Only on explicit request.
func RemoveData(l Layout) error {
	return os.RemoveAll(l.DataDir)
}

// CleanCache frees the installer's work directory: Go toolchain, build and
// module caches, downloads and staged programs. The directory "bin" is kept
// because it holds the running installer, which Windows cannot delete.
func CleanCache(l Layout) error {
	entries, err := os.ReadDir(l.CacheDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == "bin" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(l.CacheDir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// RemoveCache deletes the installer's work directory entirely, and its
// parent "KI-Basis" cache folder if nothing else is left in it.
func RemoveCache(l Layout) error {
	if err := os.RemoveAll(l.CacheDir); err != nil {
		return err
	}
	parent := filepath.Dir(l.CacheDir)
	if entries, err := os.ReadDir(parent); err == nil && len(entries) == 0 {
		return os.Remove(parent)
	}
	return nil
}
