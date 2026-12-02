package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures under testdata/v84cc728 are the example configs shipped with the previous
// release. Placeholders are replaced the way an operator would; everything else must load
// unchanged and keep its explicit values (defaults must not override them).
func loadOld(t *testing.T, name string) Config {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v84cc728", name))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "REPLACE_WITH_HASH_FROM_KEYGEN", strings.Repeat("ab", 32))
	s = strings.ReplaceAll(s, "REPLACE_WITH_MODEL_SHA256_AND_ENGINE_VERSION", "sha256-x-engine-1")
	p := filepath.Join(t.TempDir(), name)
	if err = os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("previous release example %s no longer loads: %v", name, err)
	}
	return c
}

func TestPreviousReleaseExampleConfigLoads(t *testing.T) {
	c := loadOld(t, "config.json")
	if c.Listen != "127.0.0.1:8080" || c.TimeoutSeconds != 180 || c.MaxBodyBytes != 1048576 || c.MaxOutputTokens != 2048 ||
		c.Database != "data/gateway.db" {
		t.Fatalf("explicit values changed: %+v", c)
	}
	if len(c.Keys) != 1 || c.Keys[0].ID != "first-app" || len(c.Nodes) != 1 {
		t.Fatalf("keys/nodes changed: %+v", c)
	}
	n := c.Nodes[0]
	if n.ID != "local-01" || n.URL != "http://127.0.0.1:8081" || n.Model != "gemma-4-26b-a4b" || n.Capacity != 1 {
		t.Fatalf("node changed: %+v", n)
	}
}

func TestPreviousReleaseAgentsConfigLoads(t *testing.T) {
	c := loadOld(t, "config-agents.json")
	if c.Listen != "127.0.0.1:8443" || c.TLSCert != "pki/gateway.crt" || c.TLSKey != "pki/gateway.key" ||
		c.ControlCACert != "pki/ca.crt" || c.ControlCAKey != "pki/ca.key" || len(c.Nodes) != 0 {
		t.Fatalf("explicit values changed: %+v", c)
	}
}
