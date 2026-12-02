package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// legacyPreviewDir is where `quickstart` keeps its state relative to the working directory.
const legacyPreviewDir = "data/local-preview"

// configPathFields are the config.json keys that hold absolute paths inside the data directory.
func configPathFields() []string {
	return []string{"database", "tls_cert", "tls_key", "control_ca_cert", "control_ca_key"}
}

func legacyPreviewPresent() bool {
	_, err := os.Stat(filepath.Join(legacyPreviewDir, "config.json"))
	return err == nil
}

// migrateLegacy copies a quickstart directory into dst so enrolled agents keep their CA; the
// source stays untouched and dst must not already hold a configuration.
func migrateLegacy(src, dst string) error {
	if _, err := os.Stat(filepath.Join(src, "config.json")); err != nil {
		return fmt.Errorf("migrate source has no config.json: %w", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "config.json")); err == nil {
		return errors.New("migrate target already has a config.json")
	}
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	if err = copyTree(absSrc, dst); err != nil {
		return err
	}
	return rewriteConfigPaths(filepath.Join(dst, "config.json"), absSrc, dst)
}

// copyTree copies regular files and directories; WAL side files travel with gateway.db.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyPrivateFile(path, target)
	})
}

func copyPrivateFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	return copyErr
}

// rewriteConfigPaths repoints paths below oldDir to newDir and keeps all other fields as written,
// so limits that rely on defaults stay unpinned.
func rewriteConfigPaths(path, oldDir, newDir string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err = json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	for _, field := range configPathFields() {
		var value string
		if json.Unmarshal(doc[field], &value) != nil || !strings.HasPrefix(value, oldDir) {
			continue
		}
		doc[field], _ = json.Marshal(filepath.Join(newDir, strings.TrimPrefix(value, oldDir)))
	}
	data, _ := json.MarshalIndent(doc, "", "  ")
	return os.WriteFile(path, data, 0600)
}
