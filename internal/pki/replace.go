package pki

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	journalName = ".pki-replace.journal"
	newSuffix   = ".new"
)

// Files serializes swaps of the PKI files with readers that need a matching pair (backup).
var Files sync.RWMutex

// afterRename is a test hook: a non-nil error simulates a crash after the i-th rename.
var afterRename func(i int) error

// replaceFiles swaps a set of files in one directory so that a crash never leaves a mixed set.
// Steps: write <name>.new and fsync, write the journal (the commit point) and fsync, rename in sorted
// order, remove the journal. Recover finishes an interrupted swap at the next start.
func replaceFiles(files map[string][]byte) error {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	dir := filepath.Dir(paths[0])
	for _, p := range paths {
		if filepath.Dir(p) != dir {
			return errors.New("replaceFiles: files must share one directory")
		}
		if err := writeSynced(p+newSuffix, files[p]); err != nil {
			removeNew(dir)
			return err
		}
	}
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	journal := filepath.Join(dir, journalName)
	if err := writeSynced(journal+".tmp", []byte(strings.Join(names, "\n"))); err != nil {
		removeNew(dir)
		return err
	}
	if err := os.Rename(journal+".tmp", journal); err != nil {
		removeNew(dir)
		return err
	}
	syncDir(dir)
	return finish(dir, names)
}

// Recover completes a swap interrupted by a crash, or discards leftovers of one that never committed.
// Call it before loading the PKI files.
func Recover(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, journalName))
	if errors.Is(err, os.ErrNotExist) {
		removeNew(dir)
		return nil
	}
	if err != nil {
		return err
	}
	return finish(dir, strings.Split(string(data), "\n"))
}

// finish renames every remaining <name>.new over <name> and then drops the journal.
func finish(dir string, names []string) error {
	for i, name := range names {
		target := filepath.Join(dir, name)
		if err := renameRetry(target+newSuffix, target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if afterRename != nil {
			if err := afterRename(i); err != nil {
				return err
			}
		}
	}
	syncDir(dir)
	return os.Remove(filepath.Join(dir, journalName))
}

// renameRetry tolerates short sharing violations on Windows (virus scanner, indexer) before giving up.
func renameRetry(from, to string) error {
	err := os.Rename(from, to)
	for i := 1; err != nil && !errors.Is(err, os.ErrNotExist) && i <= 5; i++ {
		time.Sleep(time.Duration(i) * 50 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}

func removeNew(dir string) {
	stray, _ := filepath.Glob(filepath.Join(dir, "*"+newSuffix))
	tmp, _ := filepath.Glob(filepath.Join(dir, journalName+".tmp"))
	for _, p := range append(stray, tmp...) {
		_ = os.Remove(p)
	}
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// syncDir makes renames durable; Windows cannot fsync a directory, so it is skipped there.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
