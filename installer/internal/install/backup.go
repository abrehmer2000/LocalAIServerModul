package install

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Data backups before an update live in <DataDir>/backups/<timestamp>. They
// let an update that fails be undone together with the program files, in
// case the new version already changed the data.

const backupsDir = "backups"

// notBackedUp are entries of DataDir that a backup never contains: the
// backups themselves, logs and the launcher's runtime files.
var notBackedUp = []string{backupsDir, "logs", "launcher.lock", "launcher-control.json"}

// BackupData copies DataDir into a new backup and returns its path. The
// processes using the data must be stopped, so that databases are
// consistent. Paths in exclude, such as model files, are left out: they are
// large and can be downloaded again; RestoreData leaves them in place.
func BackupData(l Layout, now time.Time, exclude ...string) (string, error) {
	backup := filepath.Join(l.DataDir, backupsDir, now.UTC().Format("20060102-150405"))
	err := filepath.WalkDir(l.DataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(l.DataDir, path)
		if err != nil || rel == "." {
			return err
		}
		if skipped(rel, path, exclude) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		return copyEntry(path, filepath.Join(backup, rel), d)
	})
	if err != nil {
		os.RemoveAll(backup)
		return "", err
	}
	return backup, nil
}

// RestoreData makes DataDir equal to backup again, except for the excluded
// paths, which stay as they are.
func RestoreData(l Layout, backup string, exclude ...string) error {
	entries, err := os.ReadDir(l.DataDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(l.DataDir, e.Name())
		if err := removeExcept(path, e.Name(), exclude); err != nil {
			return err
		}
	}
	return filepath.WalkDir(backup, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(backup, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(l.DataDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		return copyEntry(path, target, d)
	})
}

// PruneBackups keeps the newest keep backups.
func PruneBackups(l Layout, keep int) error {
	entries, err := os.ReadDir(filepath.Join(l.DataDir, backupsDir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // timestamps sort chronologically
	for len(names) > keep {
		if err := os.RemoveAll(filepath.Join(l.DataDir, backupsDir, names[0])); err != nil {
			return err
		}
		names = names[1:]
	}
	return nil
}

func skipped(rel, path string, exclude []string) bool {
	return slices.Contains(notBackedUp, rel) || slices.Contains(exclude, path)
}

// removeExcept deletes path unless it is excluded, a runtime entry, or a
// directory containing an excluded path; such directories are emptied of
// everything else.
func removeExcept(path, rel string, exclude []string) error {
	if skipped(rel, path, exclude) {
		return nil
	}
	if !containsExcluded(path, exclude) {
		return os.RemoveAll(path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := removeExcept(filepath.Join(path, e.Name()), filepath.Join(rel, e.Name()), exclude); err != nil {
			return err
		}
	}
	return nil
}

func containsExcluded(dir string, exclude []string) bool {
	for _, x := range exclude {
		if strings.HasPrefix(x, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// copyEntry copies a file, link or directory entry, keeping files private:
// the data holds keys and certificates.
func copyEntry(src, dst string, d fs.DirEntry) error {
	switch {
	case d.IsDir():
		return os.MkdirAll(dst, 0o700)
	case d.Type()&fs.ModeSymlink != 0:
		link, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(link, dst)
	default:
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		os.Remove(dst) // copyFile refuses to overwrite
		return copyFile(src, dst, 0o600)
	}
}
