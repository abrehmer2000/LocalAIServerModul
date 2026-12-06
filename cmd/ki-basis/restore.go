package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"localaiserver/internal/backup"
	"localaiserver/internal/pki"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"localaiserver/internal/agent"
	"localaiserver/internal/config"
	"localaiserver/internal/store"
)

// backupEntryAllowed accepts only the fixed set of backup file names.
func backupEntryAllowed(name string) bool {
	switch name {
	case "manifest.json", "agent.json", "settings.json":
		return true
	}
	return centralBackupNames()[name]
}

// extractBackupEntry copies one ZIP entry and returns its SHA-256 digest.
func extractBackupEntry(f *zip.File, destination string) (string, error) {
	target := filepath.Join(destination, f.Name)
	if e := os.MkdirAll(filepath.Dir(target), 0700); e != nil {
		return "", e
	}
	out, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	in, e := f.Open()
	if e != nil {
		out.Close()
		return "", e
	}
	defer in.Close()
	hash := sha256.New()
	count, e := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, int64(f.UncompressedSize64)+1))
	if e == nil && count != int64(f.UncompressedSize64) {
		e = errors.New("invalid_backup")
	}
	if closeErr := out.Close(); e == nil {
		e = closeErr
	}
	return hex.EncodeToString(hash.Sum(nil)), e
}

// Limits and free-space probe are variables so tests can shrink them.
var (
	restoreLimit     = backup.FileLimit
	restoreFreeSpace = agent.FreeSpace
)

// restoreReserve stays free on top of the unpacked data for the integrity check and the database's own writes.
const restoreReserve = 256 << 20

var errNotEnoughSpace = errors.New("restore_not_enough_space")

// checkBackupEntries enforces the name allowlist and size limits and checks free space before anything is written.
func checkBackupEntries(z *zip.ReadCloser, destination string) error {
	var total uint64
	seen := map[string]bool{}
	for _, f := range z.File {
		if !backupEntryAllowed(f.Name) || seen[f.Name] || !f.Mode().IsRegular() || f.UncompressedSize64 > restoreLimit(f.Name) ||
			total+f.UncompressedSize64 > backup.MaxArchiveBytes {
			return errors.New("invalid_backup")
		}
		seen[f.Name] = true
		total += f.UncompressedSize64
	}
	if free, e := restoreFreeSpace(destination); e == nil && free < total+restoreReserve {
		return errNotEnoughSpace
	}
	return nil
}

// extractBackupEntries validates all entries first, then unpacks them and returns their digests.
func extractBackupEntries(z *zip.ReadCloser, destination string) (seen map[string]bool, digests map[string]string, err error) {
	if err = checkBackupEntries(z, destination); err != nil {
		return nil, nil, err
	}
	seen, digests = map[string]bool{}, map[string]string{}
	for _, f := range z.File {
		seen[f.Name] = true
		digest, e := extractBackupEntry(f, destination)
		if e != nil {
			return nil, nil, e
		}
		if f.Name != "manifest.json" {
			digests[f.Name] = digest
		}
	}
	return seen, digests, nil
}

func unpackBackup(path, destination string) (string, error) {
	z, e := zip.OpenReader(path)
	if e != nil {
		return unpackLegacyBackup(path, destination)
	}
	defer z.Close()
	seen, digests, e := extractBackupEntries(z, destination)
	if e != nil {
		return "", e
	}
	raw, e := os.ReadFile(filepath.Join(destination, "manifest.json"))
	if e != nil {
		return "", errors.New("invalid_backup")
	}
	kind, e := backup.Validate(raw, digests)
	if e != nil {
		return "", e
	}
	return kind, checkBackupKind(kind, seen, destination)
}

func checkBackupKind(kind string, seen map[string]bool, destination string) error {
	switch kind {
	case "ki-basis-agent-backup":
		if !seen["settings.json"] {
			return errors.New("invalid_backup")
		}
		_, e := agent.Load(filepath.Join(destination, "agent.json"))
		return e
	case "ki-basis-central-backup":
		for _, name := range []string{"config.json", "gateway.db", "pki/ca.crt", "pki/ca.key", "pki/gateway.crt", "pki/gateway.key"} {
			if !seen[name] {
				return errors.New("invalid_backup")
			}
		}
		return nil
	}
	return errors.New("invalid_backup")
}

// receiveUpload stores the request body in a private temp file the caller must remove.
func (a *localAgent) receiveUpload(w http.ResponseWriter, r *http.Request, pattern string) (string, *apiError) {
	f, e := os.CreateTemp(a.dir, pattern)
	if e != nil {
		return "", newAPIError(500, "storage_failed")
	}
	_, e = io.Copy(f, http.MaxBytesReader(w, r.Body, 256<<20))
	closeErr := f.Close()
	if e != nil || closeErr != nil {
		os.Remove(f.Name())
		return "", newAPIError(400, "invalid_backup")
	}
	return f.Name(), nil
}

// loadRestoredSettings keeps this installation's writable directory and detected
// runtime when the original machine's paths no longer exist.
func (a *localAgent) loadRestoredSettings(stage string) (agentSettings, bool) {
	var settings agentSettings
	raw, e := os.ReadFile(filepath.Join(stage, "settings.json"))
	if e != nil || json.Unmarshal(raw, &settings) != nil || agent.ValidateEngineURL(settings.Engine) != nil {
		return settings, false
	}
	settings.Models = a.settings.Models
	if _, e = os.Stat(settings.Binary); e != nil {
		settings.Binary = a.settings.Binary
	}
	if validateExistingModel(settings.ExistingModel) != nil {
		settings.ExistingModel = ""
	}
	return settings, true
}

func (a *localAgent) restore(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.restoreAgent(w, r); err != nil {
		writeAPIError(w, err)
		return
	}
	writeLocalJSON(w, 201, map[string]bool{"restored": true})
}

// restoreAgent requires a.mu to be held.
func (a *localAgent) restoreAgent(w http.ResponseWriter, r *http.Request) *apiError {
	if _, e := os.Stat(filepath.Join(a.dir, "agent.json")); a.runner != nil || !os.IsNotExist(e) {
		return newAPIError(409, "restore_requires_unregistered_agent")
	}
	upload, err := a.receiveUpload(w, r, ".backup-upload-")
	if err != nil {
		return err
	}
	defer os.Remove(upload)
	stage, e := os.MkdirTemp(a.dir, ".restore-")
	if e != nil {
		return newAPIError(500, "storage_failed")
	}
	defer os.RemoveAll(stage)
	kind, e := unpackBackup(upload, stage)
	if e != nil || kind != "ki-basis-agent-backup" {
		return newAPIError(400, "invalid_backup")
	}
	settings, ok := a.loadRestoredSettings(stage)
	if !ok {
		return newAPIError(400, "invalid_backup")
	}
	settingsData, _ := json.Marshal(settings)
	if e = writePrivate(filepath.Join(a.dir, "settings.json"), settingsData); e == nil {
		identity, _ := os.ReadFile(filepath.Join(stage, "agent.json"))
		e = writePrivate(filepath.Join(a.dir, "agent.json"), identity)
	}
	if e != nil {
		return newAPIError(500, "storage_failed")
	}
	a.settings = settings
	if a.start() != nil {
		return newAPIError(500, "agent_start_failed")
	}
	return nil
}

// restoreCommand only writes to an empty destination. It never overwrites a live
// installation. Desktop launchers can call the same operation without a shell.
func restoreCommand(args []string) error {
	flags := flag.NewFlagSet("restore", flag.ContinueOnError)
	archive := flags.String("archive", "", "backup ZIP")
	dir := flags.String("dir", "", "empty destination directory")
	if e := flags.Parse(args); e != nil {
		return e
	}
	if *dir == "" || *archive == "" {
		return errors.New("archive_and_destination_required")
	}
	return restoreArchive(*archive, *dir, "")
}

// prepareCentralRestore verifies the staged central data and rebases its paths onto dest.
func prepareCentralRestore(stage, dest string) error {
	if e := validateCentralBackupTLS(stage); e != nil {
		return e
	}
	raw, e := os.ReadFile(filepath.Join(stage, "config.json"))
	if e != nil {
		return e
	}
	var cfg config.Config
	if json.Unmarshal(raw, &cfg) != nil {
		return errors.New("invalid_backup")
	}
	cfg.Database = filepath.Join(dest, "gateway.db")
	cfg.TLSCert = filepath.Join(dest, "pki", "gateway.crt")
	cfg.TLSKey = filepath.Join(dest, "pki", "gateway.key")
	cfg.ControlCACert = filepath.Join(dest, "pki", "ca.crt")
	cfg.ControlCAKey = filepath.Join(dest, "pki", "ca.key")
	if e = cfg.Validate(); e != nil {
		return e
	}
	st, e := store.Open(filepath.Join(stage, "gateway.db"))
	if e != nil {
		return e
	}
	_, e = st.Verify(context.Background(), nil)
	st.Close()
	if e != nil {
		return e
	}
	raw, _ = json.MarshalIndent(cfg, "", "  ")
	return writePrivate(filepath.Join(stage, "config.json"), raw)
}

func restoreArchive(archive, dir, expectedKind string) error {
	dest, e := filepath.Abs(dir)
	if e != nil {
		return e
	}
	if entries, e := os.ReadDir(dest); e == nil && len(entries) != 0 {
		return errors.New("restore_destination_must_be_empty")
	} else if e != nil && !os.IsNotExist(e) {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
		return e
	}
	stage, e := os.MkdirTemp(filepath.Dir(dest), ".ki-restore-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	kind, e := unpackBackup(archive, stage)
	if e != nil {
		return e
	}
	if expectedKind != "" && kind != expectedKind {
		return errors.New("invalid_backup")
	}
	if kind == "ki-basis-central-backup" {
		if e = prepareCentralRestore(stage, dest); e != nil {
			return e
		}
	}
	// An empty existing destination may be removed; nonempty data was refused above.
	if e = os.Remove(dest); e != nil && !os.IsNotExist(e) {
		return e
	}
	return os.Rename(stage, dest)
}

const centralRestoredMessage = "Zentralendaten geprüft und wiederhergestellt. Die Zentrale wurde nicht gestartet. " +
	"Vorhandene Betriebsverwaltung auf diesen Ordner umstellen; alte Instanz ausgeschaltet lassen. " +
	"Netzwerkadresse und Zertifikat bleiben erhalten und müssen zum Zielrechner passen."

// Restore central data on this manager's host only; never starts or replaces a live service.
func (a *localAgent) restoreCentral(w http.ResponseWriter, r *http.Request) {
	if !a.remoteMu.TryLock() {
		writeLocalJSON(w, 409, map[string]string{"error": "restore_in_progress"})
		return
	}
	defer a.remoteMu.Unlock()
	destination, pathErr := url.PathUnescape(r.Header.Get("X-Restore-Destination"))
	if pathErr != nil || !filepath.IsAbs(destination) || r.Header.Get("X-Restore-Confirmed") != "yes" {
		writeLocalJSON(w, 400, map[string]string{"error": "restore_destination_required"})
		return
	}
	f, err := os.CreateTemp(a.dir, ".central-restore-upload-")
	if err != nil {
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
		return
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, backup.MaxArchiveBytes))
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		writeLocalJSON(w, 400, map[string]string{"error": "invalid_backup"})
		return
	}
	if err = restoreArchive(f.Name(), destination, backup.Central); err != nil {
		code := "invalid_backup"
		if err.Error() == "restore_destination_must_be_empty" || err == errNotEnoughSpace {
			code = err.Error()
		}
		writeLocalJSON(w, 409, map[string]string{"error": code})
		return
	}
	writeLocalJSON(w, 201, map[string]any{"restored": true, "directory": filepath.Clean(destination), "message": centralRestoredMessage})
}

func validateCentralBackupTLS(dir string) error {
	ca, err := pki.Load(filepath.Join(dir, "pki/ca.crt"), filepath.Join(dir, "pki/ca.key"))
	if err != nil {
		return errors.New("invalid_backup")
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "pki/gateway.crt"), filepath.Join(dir, "pki/gateway.key"))
	if err != nil {
		return errors.New("invalid_backup")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || cert.Subject.CommonName != pki.GatewayIdentity {
		return errors.New("invalid_backup")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
		if _, err = cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			return errors.New("invalid_backup")
		}
	}
	return nil
}
