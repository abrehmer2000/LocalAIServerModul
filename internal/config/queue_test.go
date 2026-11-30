package config

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"
)

func TestQueueLimits(t *testing.T) {
	h := sha256.Sum256([]byte("key"))
	base := func() Config {
		return Config{Listen: "127.0.0.1:8080", TimeoutSeconds: 60, MaxBodyBytes: 1024, MaxOutputTokens: 128, Keys: []Key{{ID: "app", SHA256: hex.EncodeToString(h[:])}}, Nodes: []Node{{ID: "n", URL: "http://127.0.0.1:1", Model: "m", UpstreamModel: "m", Revision: "r", Capacity: 1}}}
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
	if m, w := base().QueueLimits(); m != 256 || w != 60*time.Second {
		t.Errorf("defaults: %d %v", m, w)
	}
}
