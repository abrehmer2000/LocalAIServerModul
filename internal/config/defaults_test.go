package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

func loadRaw(t *testing.T, extra string) Config {
	t.Helper()
	h := sha256.Sum256([]byte("key"))
	path := t.TempDir() + "/config.json"
	raw := `{"listen":"127.0.0.1:8080"` + extra + `,"keys":[{"id":"app","sha256":"` + hex.EncodeToString(h[:]) +
		`"}],"nodes":[{"id":"n","url":"http://127.0.0.1:1","model":"m","upstream_model":"m","revision":"r","capacity":1}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoadDefaultsForCodingClients(t *testing.T) {
	c := loadRaw(t, "")
	if c.MaxOutputTokens != 32768 || c.MaxBodyBytes != 8<<20 || c.TimeoutSeconds != 900 || c.QueueWaitSeconds != 120 {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestLoadKeepsExplicitValues(t *testing.T) {
	c := loadRaw(t, `,"max_output_tokens":2048,"max_body_bytes":1048576,"timeout_seconds":180`)
	if c.MaxOutputTokens != 2048 || c.MaxBodyBytes != 1<<20 || c.TimeoutSeconds != 180 {
		t.Fatalf("explicit values changed: %+v", c)
	}
}
