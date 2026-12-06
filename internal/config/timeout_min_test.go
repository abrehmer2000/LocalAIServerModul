package config

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The agent waits for a model to load at most timeout_seconds minus a 30 s margin, so shorter timeouts make no sense.
func TestTimeoutMinimum(t *testing.T) {
	h := sha256.Sum256([]byte("key"))
	for secs, valid := range map[int]bool{59: false, 60: true, 3600: true, 3601: false} {
		c := Config{
			Listen:          "127.0.0.1:8080",
			TimeoutSeconds:  secs,
			MaxBodyBytes:    1024,
			MaxOutputTokens: 128,
			Keys:            []Key{{ID: "app", SHA256: hex.EncodeToString(h[:])}},
			Nodes:           []Node{{ID: "n", URL: "http://127.0.0.1:1", Model: "m", UpstreamModel: "m", Revision: "r", Capacity: 1}},
		}
		if err := c.Validate(); (err == nil) != valid {
			t.Errorf("timeout_seconds %d: %v", secs, err)
		}
	}
}
