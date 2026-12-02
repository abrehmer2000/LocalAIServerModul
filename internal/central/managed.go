package central

import (
	"encoding/json"
	"errors"
	"fmt"
	"localaiserver/internal/apikey"
	"localaiserver/internal/config"
	"localaiserver/internal/pki"
	"log/slog"
	"net"
	"os"
	"path/filepath"
)

// accessFileNames are the credential files a managed directory may hold, in lookup order.
func accessFileNames() []string {
	return []string{"admin-access.json", "access.json", "new-api-key.json"}
}

type accessFile struct {
	Key string `json:"key"`
}

// localConfiguration loads or creates the managed configuration in dir and returns the
// admin key to show; it is empty when the existing configuration no longer matches any access file.
func localConfiguration(dir string, port int) (config.Config, string, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return config.Config{}, "", err
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return config.Config{}, "", err
	}
	configPath := filepath.Join(absolute, "config.json")
	if _, err = os.Stat(configPath); err == nil {
		return existingConfiguration(absolute, configPath)
	} else if !os.IsNotExist(err) {
		return config.Config{}, "", err
	}
	return createConfiguration(absolute, port)
}

// existingConfiguration treats the file as authoritative so a rotated or revoked key is never resurrected.
func existingConfiguration(dir, configPath string) (config.Config, string, error) {
	existing, err := config.Load(configPath)
	if err != nil {
		return config.Config{}, "", err
	}
	WarnLegacyLimits(existing)
	for _, name := range accessFileNames() {
		var access accessFile
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || json.Unmarshal(raw, &access) != nil {
			continue
		}
		hash := apikey.Hash(access.Key)
		for _, k := range existing.Keys {
			if k.SHA256 == hash {
				return existing, access.Key, nil
			}
		}
	}
	return existing, "", nil
}

func createConfiguration(dir string, port int) (config.Config, string, error) {
	pkiDir := filepath.Join(dir, "pki")
	if _, err := os.Stat(pkiDir); os.IsNotExist(err) {
		if err = pki.Init(pkiDir, "127.0.0.1"); err != nil {
			return config.Config{}, "", err
		}
	} else if err != nil {
		return config.Config{}, "", err
	}
	key, err := loadOrCreateAccess(filepath.Join(dir, "access.json"))
	if err != nil {
		return config.Config{}, "", err
	}
	c := newLocalConfig(dir, pkiDir, port, key)
	// Limits stay 0 in the written file so config.Load applies the current defaults on every
	// start (future default changes reach this installation); validate the defaulted copy.
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return c, "", err
	}
	c.ApplyDefaults()
	if err = c.Validate(); err != nil {
		return c, "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "config.json"), data, 0600); err != nil {
		return c, "", err
	}
	return c, key, nil
}

func newLocalConfig(dir, pkiDir string, port int, key string) config.Config {
	return config.Config{
		Listen:        net.JoinHostPort("127.0.0.1", fmt.Sprint(port)),
		Database:      filepath.Join(dir, "gateway.db"),
		TLSCert:       filepath.Join(pkiDir, "gateway.crt"),
		TLSKey:        filepath.Join(pkiDir, "gateway.key"),
		ControlCACert: filepath.Join(pkiDir, "ca.crt"),
		ControlCAKey:  filepath.Join(pkiDir, "ca.key"),
		Keys:          []config.Key{{ID: "local-preview", Admin: true, SHA256: apikey.Hash(key)}},
		Nodes:         []config.Node{},
	}
}

// loadOrCreateAccess reads the private access file, creating it with a fresh key if absent.
func loadOrCreateAccess(path string) (string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return createAccess(path)
	}
	if err != nil {
		return "", err
	}
	var access accessFile
	if err = json.Unmarshal(data, &access); err != nil || len(access.Key) != 67 {
		return "", errors.New("invalid local access file")
	}
	return access.Key, nil
}

func createAccess(path string) (string, error) {
	key, _, err := apikey.New()
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(accessFile{Key: key})
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(data)
	if closeErr := f.Close(); writeErr == nil {
		writeErr = closeErr
	}
	return key, writeErr
}

// WarnLegacyLimits flags configs written by older quickstart versions, which pinned limits
// too small for Claude Code. The operator's file is never changed silently.
func WarnLegacyLimits(c config.Config) {
	if c.TimeoutSeconds == 180 && c.MaxBodyBytes == 1<<20 && c.MaxOutputTokens == 2048 {
		slog.Warn("config.json enthält die alten Quickstart-Limits (timeout_seconds 180, max_body_bytes 1048576, max_output_tokens 2048);" +
			" Claude-Code-Anfragen können scheitern. Setzen Sie die drei Felder auf 0 (Standard 900 / 8 MiB / 32768). / Old quickstart " +
			"limits found; set the three fields to 0 to use the current defaults.")
	}
}
