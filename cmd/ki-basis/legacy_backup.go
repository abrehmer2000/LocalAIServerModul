package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"localaiserver/internal/backup"
)

// centralBackupNames lists the files a central backup may carry; legacy and ZIP extraction share it.
func centralBackupNames() map[string]bool {
	names := map[string]bool{}
	for _, name := range []string{
		"config.json", "gateway.db", "pki/ca.crt", "pki/ca.key", "pki/gateway.crt", "pki/gateway.key",
		"access.json", "admin-access.json", "new-api-key.json", "pki/ca-legacy.crt",
	} {
		names[name] = true
	}
	return names
}

// legacyFiles holds the accepted entries of a pilot archive, keyed by relative name.
type legacyFiles struct {
	central map[string][]byte
	agent   map[string][]byte
	total   int64
}

// target returns the destination map and relative name for an archive entry, or nil to skip it.
func (l *legacyFiles) target(name string, centralNames map[string]bool) (map[string][]byte, string) {
	relative, ok := strings.CutPrefix(name, "workspace/ki-daten/")
	if !ok {
		return nil, ""
	}
	if relative == "agent/agent.json" || relative == "agent/settings.json" {
		return l.agent, strings.TrimPrefix(relative, "agent/")
	}
	if centralNames[relative] {
		return l.central, relative
	}
	return nil, ""
}

// Pilot archives are held in memory, so they keep the small limits; a larger one is no pilot backup.
func (l *legacyFiles) add(reader *tar.Reader, header *tar.Header, target map[string][]byte, relative string) error {
	if header.Typeflag != tar.TypeReg || header.Size < 0 || header.Size > backup.MaxFileBytes || l.total+header.Size > 2*backup.MaxFileBytes {
		return errors.New("invalid_backup")
	}
	if _, duplicate := target[relative]; duplicate {
		return errors.New("invalid_backup")
	}
	data, e := io.ReadAll(io.LimitReader(reader, header.Size+1))
	if e != nil || int64(len(data)) != header.Size {
		return errors.New("invalid_backup")
	}
	l.total += header.Size
	target[relative] = data
	return nil
}

func readLegacyTar(reader *tar.Reader) (*legacyFiles, error) {
	files := &legacyFiles{central: map[string][]byte{}, agent: map[string][]byte{}}
	centralNames := centralBackupNames()
	for count := 0; ; count++ {
		if count > 10000 {
			return nil, errors.New("invalid_backup")
		}
		header, e := reader.Next()
		if e == io.EOF {
			return files, nil
		}
		if e != nil {
			return nil, errors.New("invalid_backup")
		}
		name := strings.TrimPrefix(header.Name, "./")
		if name != path.Clean(name) || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") {
			continue
		}
		target, relative := files.target(name, centralNames)
		if target == nil {
			continue
		}
		if e = files.add(reader, header, target, relative); e != nil {
			return nil, e
		}
	}
}

// One-time bridge for the two original pilot backups. Never extracts host SSH
// keys, binaries, model weights or arbitrary archive paths. Normal backups use ZIP.
func unpackLegacyBackup(source, destination string) (string, error) {
	f, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(io.LimitReader(f, 1<<30))
	if err != nil {
		return "", errors.New("invalid_backup")
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: gz, N: 2 << 30}
	legacy, err := readLegacyTar(tar.NewReader(limited))
	if err != nil {
		return "", err
	}
	// Consume the gzip trailer too, so truncated/corrupt legacy archives fail closed.
	if _, err = io.Copy(io.Discard, limited); err != nil || limited.N == 0 {
		return "", errors.New("invalid_backup")
	}
	kind, files := backup.Agent, legacy.agent
	if _, ok := legacy.central["config.json"]; ok {
		kind, files = backup.Central, legacy.central
	}
	converted, err := convertLegacyToZip(kind, files, filepath.Dir(destination))
	if err != nil {
		return "", err
	}
	defer os.Remove(converted)
	return unpackBackup(converted, destination)
}

// convertLegacyToZip writes the validated entries as a normal backup ZIP and returns its path.
func convertLegacyToZip(kind string, files map[string][]byte, dir string) (string, error) {
	digests := map[string]string{}
	for name, data := range files {
		digests[name] = backup.Digest(data)
	}
	manifest, _ := backup.Encode(kind, digests)
	if _, err := backup.Validate(manifest, digests); err != nil {
		return "", err
	}
	converted, err := os.CreateTemp(dir, ".pilot-converted-*.zip")
	if err != nil {
		return "", err
	}
	files["manifest.json"] = manifest
	if err = writeZipEntries(converted, files); err != nil {
		converted.Close()
		os.Remove(converted.Name())
		return "", err
	}
	if err = converted.Close(); err != nil {
		os.Remove(converted.Name())
		return "", err
	}
	return converted.Name(), nil
}

func writeZipEntries(out io.Writer, files map[string][]byte) error {
	writer := zip.NewWriter(out)
	for name, data := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0600)
		entry, e := writer.CreateHeader(header)
		if e != nil {
			writer.Close()
			return e
		}
		if _, e = entry.Write(data); e != nil {
			writer.Close()
			return e
		}
	}
	return writer.Close()
}
