package gateway

import (
	"crypto/subtle"
	"encoding/hex"
	"localaiserver/internal/config"
)

// keyLookup resolves the SHA-256 of a presented API key to its record.
type keyLookup interface {
	lookup(sha256 [32]byte) (config.Key, bool)
}

// configKeys is the key list of the configuration file.
type configKeys []config.Key

// lookup compares against every key so the time taken does not reveal which one matched.
func (ks configKeys) lookup(sha256 [32]byte) (config.Key, bool) {
	var found config.Key
	ok := false
	for _, k := range ks {
		expected, _ := hex.DecodeString(k.SHA256)
		if subtle.ConstantTimeCompare(sha256[:], expected) == 1 {
			found, ok = k, true
		}
	}
	return found, ok
}
