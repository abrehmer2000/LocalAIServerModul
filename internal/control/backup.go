package control

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"localaiserver/internal/backup"
	"localaiserver/internal/event"
	"localaiserver/internal/pki"
)

func (s *Service) backup(w http.ResponseWriter, r *http.Request) {
	e := event.FromContext(r.Context())
	e.Type = "admin.backup_requested"
	e.Status = 202
	if s.store.Append(r.Context(), e) != nil {
		deny(w, 503)
		return
	}
	dir, err := os.MkdirTemp("", "ki-basis-backup-")
	if err != nil {
		deny(w, 500)
		return
	}
	defer os.RemoveAll(dir)
	snapshot := filepath.Join(dir, "gateway.db")
	if s.store.Snapshot(r.Context(), snapshot) != nil {
		deny(w, 503)
		return
	}
	archive := filepath.Join(dir, "backup.zip")
	size, err := s.backupZip(snapshot, archive)
	if err != nil {
		deny(w, 500)
		return
	}
	f, err := os.Open(archive)
	if err != nil {
		deny(w, 500)
		return
	}
	defer f.Close()
	e.Type = "admin.backup_created"
	e.Status = 200
	if s.store.Append(r.Context(), e) != nil {
		deny(w, 503)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="ki-basis-zentrale-backup.zip"`)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, f) // headers are sent; a failed write means the client left
}

// backupWriter adds files to the backup ZIP and records their digests for the manifest.
type backupWriter struct {
	zip     *zip.Writer
	digests map[string]string
}

func newBackupWriter(out io.Writer) *backupWriter {
	return &backupWriter{zip: zip.NewWriter(out), digests: map[string]string{}}
}

func (b *backupWriter) add(name string, in io.Reader) error {
	h := &zip.FileHeader{Name: name, Method: zip.Deflate}
	h.SetMode(0600)
	f, e := b.zip.CreateHeader(h)
	if e != nil {
		return e
	}
	hash := sha256.New()
	// One byte over the limit proves the file is too big; restore would refuse such an archive.
	n, e := io.Copy(io.MultiWriter(f, hash), io.LimitReader(in, int64(backup.FileLimit(name))+1))
	if e == nil && uint64(n) > backup.FileLimit(name) {
		e = errors.New("backup_file_too_large")
	}
	if name != "manifest.json" {
		b.digests[name] = hex.EncodeToString(hash.Sum(nil))
	}
	return e
}

func (b *backupWriter) addFile(name, path string) error {
	in, e := os.Open(path)
	if e != nil {
		return e
	}
	defer in.Close()
	return b.add(name, in)
}

// backupZip streams the portable central backup (config, database snapshot, PKI, access files and manifest)
// into a file and returns its size. The database is never held in memory.
func (s *Service) backupZip(snapshot, archive string) (int64, error) {
	out, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	z := newBackupWriter(out)
	add, addFile := z.add, z.addFile
	cfg := s.config
	// Store portable paths. Restoration chooses the destination directory.
	cfg.Database = "gateway.db"
	cfg.TLSCert = "pki/gateway.crt"
	cfg.TLSKey = "pki/gateway.key"
	cfg.ControlCACert = "pki/ca.crt"
	cfg.ControlCAKey = "pki/ca.key"
	configData, _ := json.MarshalIndent(cfg, "", "  ")
	err = add("config.json", bytes.NewReader(configData))
	pki.Files.RLock() // a reissue must not swap gateway.crt and gateway.key between the two reads
	defer pki.Files.RUnlock()
	for name, path := range map[string]string{
		"gateway.db":      snapshot,
		"pki/gateway.crt": s.config.TLSCert,
		"pki/gateway.key": s.config.TLSKey,
		"pki/ca.crt":      s.config.ControlCACert,
		"pki/ca.key":      s.config.ControlCAKey,
	} {
		if err != nil {
			break
		}
		err = addFile(name, path)
	}
	if err == nil {
		legacyCA := filepath.Join(filepath.Dir(s.config.ControlCACert), pki.LegacyCAFile)
		if e := addFile("pki/"+pki.LegacyCAFile, legacyCA); e != nil && !os.IsNotExist(e) {
			err = e
		}
	}
	base := filepath.Dir(s.config.Database)
	for _, name := range []string{"access.json", "admin-access.json", "new-api-key.json"} {
		if raw, e := os.ReadFile(filepath.Join(base, name)); e == nil && len(raw) <= 65536 && err == nil {
			err = add(name, bytes.NewReader(raw))
		}
	}
	manifest, _ := backup.Encode(backup.Central, z.digests)
	if err == nil {
		err = add("manifest.json", bytes.NewReader(manifest))
	}
	if closeErr := z.zip.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}
	info, err := out.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
