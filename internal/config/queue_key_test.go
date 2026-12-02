package config

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestQueueMaxPerKeyValidation(t *testing.T) {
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
		max, perKey int
		valid       bool
	}{{100, 0, true}, {100, 100, true}, {100, 101, false}, {100, -1, false}} {
		c := base()
		c.QueueMax, c.QueueMaxPerKey = tt.max, tt.perKey
		if err := c.Validate(); (err == nil) != tt.valid {
			t.Errorf("%+v err=%v", tt, err)
		}
	}
}
