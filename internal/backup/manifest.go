// Package backup defines the shared, portable backup contract for central and agents.
package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Agent is the manifest kind of an agent backup.
const Agent = "ki-basis-agent-backup"

// Central is the manifest kind of a central backup.
const Central = "ki-basis-central-backup"

// Manifest lists the files of a backup with their digests.
type Manifest struct {
	Format          string            `json:"format"`
	Version         int               `json:"version"`
	CreatedAt       string            `json:"created_at"`
	ContainsSecrets bool              `json:"contains_secrets"`
	ModelsIncluded  bool              `json:"models_included"`
	RuntimeIncluded bool              `json:"runtime_included"`
	Files           map[string]string `json:"files,omitempty"`
}

// Digest returns the hex SHA-256 of data.
func Digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

// Encode builds the manifest of kind for files (name to digest) as JSON.
func Encode(kind string, files map[string]string) ([]byte, error) {
	return json.Marshal(Manifest{
		Format:          kind,
		Version:         2,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
		ContainsSecrets: true,
		Files:           files,
	})
}

// Validate checks versions 1 and 2, which share a file layout; version 2 also checks every payload.
func Validate(raw []byte, files map[string]string) (string, error) {
	var m Manifest
	if json.Unmarshal(raw, &m) != nil || (m.Version != 1 && m.Version != 2) {
		return "", errors.New("invalid_backup")
	}
	var required []string
	allowed := map[string]bool{}
	switch m.Format {
	case Agent:
		required = []string{"agent.json", "settings.json"}
	case Central:
		required = []string{"gateway.db", "config.json", "pki/ca.crt", "pki/ca.key", "pki/gateway.crt", "pki/gateway.key"}
		for _, name := range []string{"access.json", "admin-access.json", "new-api-key.json", "pki/ca-legacy.crt"} {
			allowed[name] = true
		}
	default:
		return "", errors.New("invalid_backup")
	}
	for _, name := range required {
		allowed[name] = true
		if _, ok := files[name]; !ok {
			return "", errors.New("invalid_backup")
		}
	}
	for name, digest := range files {
		if !allowed[name] || (m.Version == 2 && m.Files[name] != digest) {
			return "", errors.New("invalid_backup")
		}
	}
	if m.Version == 2 && len(m.Files) != len(files) {
		return "", errors.New("invalid_backup")
	}
	return m.Format, nil
}
