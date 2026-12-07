// Package core is the installer's only coupling to the KI-Basis core. It
// knows the core's command line, the files it writes and its local HTTP
// interfaces; no other package does. Every contract used here is listed in
// docs/ARCHITEKTUR.md ("Kopplung an den Kern"), and a change on the core
// side should only ever need a change in this package.
package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// LoginUser is the pseudonymous user ID the core's quickstart logs the
// browser in with; the installer uses the same one.
const LoginUser = "local-preview"

// Central is a Zentrale ("ki-basis quickstart") with its data directory and
// the two loopback ports it listens on.
type Central struct {
	Dir         string `json:"dir"`
	UIPort      int    `json:"ui_port"`      // browser interface, plain HTTP
	GatewayPort int    `json:"gateway_port"` // OpenAI-compatible API and agent control, TLS
}

// Args is the command line that runs the Zentrale without opening a browser.
// The gateway port only takes effect when the data directory is created;
// afterwards the core keeps the one in its config.json.
func (c Central) Args() []string {
	return []string{"quickstart", "--dir", c.Dir, "--port", strconv.Itoa(c.UIPort), "--gateway-port", strconv.Itoa(c.GatewayPort)}
}

// Initialized reports whether quickstart has created the data directory.
func (c Central) Initialized() bool {
	_, err := os.Stat(filepath.Join(c.Dir, "config.json"))
	return err == nil
}

// ConfiguredGatewayPort returns the gateway port quickstart wrote into
// config.json when it created the data directory; later runs keep it.
func (c Central) ConfiguredGatewayPort() (int, error) {
	raw, err := os.ReadFile(filepath.Join(c.Dir, "config.json"))
	if err != nil {
		return 0, err
	}
	var config struct {
		Listen string `json:"listen"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return 0, fmt.Errorf("config.json: %w", err)
	}
	_, port, err := net.SplitHostPort(config.Listen)
	if err != nil {
		return 0, fmt.Errorf("config.json listen %q: %w", config.Listen, err)
	}
	return strconv.Atoi(port)
}

// UIURL is the address of the browser interface.
func (c Central) UIURL() string {
	return "http://127.0.0.1:" + strconv.Itoa(c.UIPort)
}

// GatewayURL is the address agents and the admin API use. Its host must be
// 127.0.0.1: that is the name in the gateway certificate quickstart creates.
func (c Central) GatewayURL() string {
	return "https://127.0.0.1:" + strconv.Itoa(c.GatewayPort)
}

// UIAnswers reports whether the browser interface responds.
func (c Central) UIAnswers(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.UIURL()+"/", nil)
	if err != nil {
		return false, err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

func (c Central) caFile() string { return filepath.Join(c.Dir, "pki", "ca.crt") }

// accessFiles are the files quickstart may keep the administrator key in,
// in the order it checks them (core: localConfiguration in quickstart.go).
var accessFiles = []string{"admin-access.json", "access.json", "new-api-key.json"}

// LoginKey returns the administrator key quickstart itself would use: the
// first access file whose key is still listed in config.json. A rotated or
// revoked key is never returned.
func (c Central) LoginKey() (string, error) {
	raw, err := os.ReadFile(filepath.Join(c.Dir, "config.json"))
	if err != nil {
		return "", err
	}
	var config struct {
		Keys []struct {
			SHA256 string `json:"sha256"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return "", fmt.Errorf("config.json: %w", err)
	}
	for _, name := range accessFiles {
		data, err := os.ReadFile(filepath.Join(c.Dir, name))
		if err != nil {
			continue
		}
		var access struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(data, &access) != nil || access.Key == "" {
			continue
		}
		sum := sha256.Sum256([]byte(access.Key))
		for _, k := range config.Keys {
			if k.SHA256 == hex.EncodeToString(sum[:]) {
				return access.Key, nil
			}
		}
	}
	return "", errors.New("no valid administrator key in the Zentrale data directory")
}

// LoginURL opens the browser interface already logged in, in the same
// "#access=" form quickstart uses. The key stays in the URL fragment, which
// the browser never sends to a server.
func (c Central) LoginURL() (string, error) {
	key, err := c.LoginKey()
	if err != nil {
		return "", err
	}
	login, err := json.Marshal(map[string]string{"key": key, "user": LoginUser})
	if err != nil {
		return "", err
	}
	return c.UIURL() + "/#access=" + base64.RawURLEncoding.EncodeToString(login), nil
}
