package agent

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
)

// engineKeyEnv is the environment variable llama-server reads its API key from (--api-key equivalent).
// The key goes through the environment, not the command line, so it is not visible in `ps` output.
// llama-server loopback listeners are otherwise open to every local user of the agent host.
const engineKeyEnv = "LLAMA_API_KEY"

// newEngineKey returns a fresh random 32-byte key (hex). It is never logged and never reported.
func newEngineKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS random source failing is unrecoverable
	}
	return hex.EncodeToString(b)
}

// keyring maps an engine instance (host:port) to the API key of its current process.
type keyring struct{ m sync.Map }

func (k *keyring) set(hostport, key string) { k.m.Store(hostport, key) }
func (k *keyring) drop(hostport string)     { k.m.Delete(hostport) }

// get returns the key of the instance, "" when it is not managed here (external engine).
func (k *keyring) get(hostport string) string {
	v, _ := k.m.Load(hostport)
	s, _ := v.(string)
	return s
}

// authorize sets the engine bearer token on a request to the instance at hostport, if it has one.
func (k *keyring) authorize(req *http.Request, hostport string) {
	if key := k.get(hostport); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
}
