package control

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"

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
	archive, err := s.backupZip(snapshot)
	if err != nil {
		deny(w, 500)
		return
	}
	e.Type = "admin.backup_created"
	e.Status = 200
	if s.store.Append(r.Context(), e) != nil {
		deny(w, 503)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="ki-basis-zentrale-backup.zip"`)
	_, _ = w.Write(archive) // headers are sent; a failed write means the client left
}

// backupZip assembles the portable central backup (config, database snapshot, PKI, access files and manifest).
func (s *Service) backupZip(snapshot string) ([]byte, error) {
	var buffer bytes.Buffer
	z := zip.NewWriter(&buffer)
	digests := map[string]string{}
	add := func(name string, data []byte) error {
		if name != "manifest.json" {
			digests[name] = backup.Digest(data)
		}
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0600)
		f, e := z.CreateHeader(h)
		if e == nil {
			_, e = f.Write(data)
		}
		return e
	}
	cfg := s.config
	// Store portable paths. Restoration chooses the destination directory.
	cfg.Database = "gateway.db"
	cfg.TLSCert = "pki/gateway.crt"
	cfg.TLSKey = "pki/gateway.key"
	cfg.ControlCACert = "pki/ca.crt"
	cfg.ControlCAKey = "pki/ca.key"
	configData, _ := json.MarshalIndent(cfg, "", "  ")
	err := add("config.json", configData)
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
		raw, e := readBackupFile(path)
		if e != nil {
			err = e
			break
		}
		err = add(name, raw)
	}
	if raw, e := os.ReadFile(filepath.Join(filepath.Dir(s.config.ControlCACert), pki.LegacyCAFile)); e == nil && err == nil {
		err = add("pki/"+pki.LegacyCAFile, raw)
	}
	base := filepath.Dir(s.config.Database)
	for _, name := range []string{"access.json", "admin-access.json", "new-api-key.json"} {
		if raw, e := os.ReadFile(filepath.Join(base, name)); e == nil && len(raw) <= 65536 && err == nil {
			err = add(name, raw)
		}
	}
	manifest, _ := backup.Encode(backup.Central, digests)
	if err == nil {
		err = add("manifest.json", manifest)
	}
	if closeErr := z.Close(); err == nil {
		err = closeErr
	}
	return buffer.Bytes(), err
}

// readBackupFile reads one backup member; the cap keeps a wrong path from filling memory.
func readBackupFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (128<<20)+1))
	if err == nil && len(raw) > 128<<20 {
		err = errors.New("backup_file_too_large")
	}
	return raw, err
}
