package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"localaiserver/internal/pki"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// cliConn is the verified connection of the client commands (ls, ps, run, stop, pull) to a Zentrale.
type cliConn struct {
	base   string
	key    string
	client *http.Client
}

// cliConnect resolves address, API key and CA from the environment first, then from the local installation in dir.
// TLS is always verified; without a CA file only an explicit KI_BASIS_URL may fall back to the system trust store.
func cliConnect(dir string, getenv func(string) string) (*cliConn, error) {
	if dir == "" {
		dir = getenv("KI_BASIS_DIR")
	}
	if dir == "" {
		dir = defaultZentraleDir()
	}
	base := strings.TrimRight(getenv("KI_BASIS_URL"), "/")
	explicit := base != ""
	if !explicit {
		base = "https://" + localGatewayAddress(dir)
	}
	key := getenv("KI_BASIS_API_KEY")
	if key == "" {
		key = readAdminKey(dir)
	}
	if key == "" {
		return nil, fmt.Errorf("kein API-Schlüssel lesbar. Setzen Sie KI_BASIS_API_KEY (Dashboard, Bereich „API-Schlüssel“) "+
			"oder starten Sie den Befehl mit Administratorrechten (sudo), damit die Zugangsdatei in %s gelesen werden kann", dir)
	}
	caPath := getenv("KI_BASIS_CA")
	if caPath == "" {
		caPath = filepath.Join(dir, "pki", "ca.crt")
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if raw, err := os.ReadFile(caPath); err == nil {
		if tlsConfig.RootCAs, err = pki.Roots(raw); err != nil {
			return nil, fmt.Errorf("das CA-Zertifikat %s ist ungültig", caPath)
		}
	} else if !explicit || getenv("KI_BASIS_CA") != "" {
		return nil, fmt.Errorf("CA-Zertifikat nicht lesbar (%s). Setzen Sie KI_BASIS_CA auf die CA-Datei "+
			"(Dashboard, „Im Netzwerk freigeben“, „CA-Zertifikat herunterladen“) oder starten Sie mit Administratorrechten", caPath)
	}
	// No overall timeout: answers stream for minutes. Cancellation comes from the request context.
	transport := &http.Transport{TLSClientConfig: tlsConfig, TLSHandshakeTimeout: 10 * time.Second}
	return &cliConn{base: base, key: key, client: &http.Client{Transport: transport}}, nil
}

// localGatewayAddress is the loopback address of the installation's gateway (default 127.0.0.1:8443).
func localGatewayAddress(dir string) string {
	fallback := fmt.Sprintf("127.0.0.1:%d", defaultAPIPort)
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	var cfg struct {
		Listen string `json:"listen"`
	}
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return fallback
	}
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return fallback
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// connectionError turns transport failures into a hint the user can act on.
func (c *cliConn) connectionError(err error) error {
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &unknown), errors.As(err, &host):
		return fmt.Errorf("das Zertifikat der Zentrale %s wird nicht bestätigt. Prüfen Sie KI_BASIS_CA und KI_BASIS_URL "+
			"(die Adresse muss im Zertifikat stehen)", c.base)
	}
	return fmt.Errorf("die Zentrale unter %s ist nicht erreichbar (läuft der Dienst? Adresse mit KI_BASIS_URL ändern): %w", c.base, err)
}
