// Package apikey creates and hashes gateway API keys.
package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// Prefix starts every API key.
const Prefix = "kb_"

// New returns a fresh key and its SHA-256 hex digest as stored in the configuration.
func New() (plain, sha256hex string, err error) {
	var b [32]byte
	if _, err = rand.Read(b[:]); err != nil {
		return "", "", fmt.Errorf("generate api key: %w", err)
	}
	plain = Prefix + hex.EncodeToString(b[:])
	return plain, Hash(plain), nil
}

// Hash returns the SHA-256 hex digest of plain.
func Hash(plain string) string {
	h := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(h[:])
}
