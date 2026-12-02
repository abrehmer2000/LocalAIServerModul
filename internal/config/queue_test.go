package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
	"time"
)

func TestQueueLimits(t *testing.T) {
	h := sha256.Sum256([]byte("key"))
	base := func() Config {
		return Config{
			Listen:          "127.0.0.1:8080",
			TimeoutSeconds:  60,
			MaxBodyBytes:    1024,
			MaxOutputTokens: 128,
			Keys:            []Key{{ID: "app", SHA256: hex.EncodeToString(h[:])}},
			Nodes:           []Node{{ID: "n", URL: "http://127.0.0.1:1", Model: "m", UpstreamModel: "m", Revision: "r", Capacity: 1}},
		}
	}
	for _, tt := range []struct {
		max, wait int
		valid     bool
	}{{0, 0, true}, {100000, 60, true}, {100001, 10, false}, {-1, 10, false}, {10, 61, false}, {10, -1, false}} {
		c := base()
		c.QueueMax, c.QueueWaitSeconds = tt.max, tt.wait
		if err := c.Validate(); (err == nil) != tt.valid {
			t.Errorf("%+v err=%v", tt, err)
		}
	}
	c := base()
	c.QueueMax, c.QueueWaitSeconds = 7, 9
	if m, w := c.QueueLimits(); m != 7 || w != 9*time.Second {
		t.Errorf("limits: %d %v", m, w)
	}
}

// A config written before the queue existed (short timeout, no queue fields) must still load.
func TestLoadQueueDefaultsFitShortTimeout(t *testing.T) {
	h := sha256.Sum256([]byte("key"))
	path := t.TempDir() + "/config.json"
	raw := `{"listen":"127.0.0.1:8080","timeout_seconds":60,"keys":[{"id":"app","sha256":"` + hex.EncodeToString(h[:]) +
		`"}],"nodes":[{"id":"n","url":"http://127.0.0.1:1","model":"m","upstream_model":"m","revision":"r","capacity":1}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.QueueWaitSeconds != 60 || c.QueueMax != 256 {
		t.Fatalf("defaults: wait=%d max=%d", c.QueueWaitSeconds, c.QueueMax)
	}
}
