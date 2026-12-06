package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/pki"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// cliConn is the verified connection of the client commands (ls, ps, run, stop, pull) to a Zentrale.
type cliConn struct {
	base   string
	key    string
	client *http.Client
}

// elevateHint names how to start a command with the rights to read the installation's files.
func elevateHint() string {
	if runtime.GOOS == "windows" {
		return "in einer Konsole „Als Administrator ausführen“"
	}
	return "mit Administratorrechten (sudo)"
}

// checkBaseURL lets the API key travel only over https; plain http is accepted for the local machine (with a warning).
func checkBaseURL(base string, warn io.Writer) error {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return fmt.Errorf("KI_BASIS_URL „%s“ ist keine gültige Adresse (erwartet: https://host:port)", base)
	}
	if u.Scheme == "https" {
		return nil
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); u.Scheme == "http" && (host == "localhost" || ip != nil && ip.IsLoopback()) {
		fmt.Fprintln(warn, "Warnung: KI_BASIS_URL nutzt http ohne Verschlüsselung (nur auf diesem Rechner vertretbar).")
		return nil
	}
	return fmt.Errorf("KI_BASIS_URL muss mit https:// beginnen, damit der API-Schlüssel nie im Klartext übers Netz geht "+
		"(http ist nur für localhost erlaubt): %s", base)
}

// cliAccess is where a client command connects: address, key and CA, from the first source that has them.
type cliAccess struct {
	base, key, caPath string
	explicitURL       bool // the address was set by the user, so a missing CA falls back to the system trust store
	explicitCA        bool // the CA path was set by the user, so it must be readable
}

// resolveAccess looks for the connection data in this order: environment variables, the per-user access file
// (ki-basis login), the local installation in dir (needs administrator rights).
func resolveAccess(dir string, getenv func(string) string, warn io.Writer) (cliAccess, error) {
	if dir == "" {
		dir = getenv("KI_BASIS_DIR")
	}
	if dir == "" {
		dir = defaultZentraleDir()
	}
	user, err := readUserAccess()
	if err != nil {
		return cliAccess{}, err
	}
	var a cliAccess
	a.base = strings.TrimRight(getenv("KI_BASIS_URL"), "/")
	if a.base == "" {
		a.base = strings.TrimRight(user.URL, "/")
	}
	a.explicitURL = a.base != ""
	if !a.explicitURL {
		a.base = "https://" + localGatewayAddress(dir)
	} else if err = checkBaseURL(a.base, warn); err != nil {
		return a, err
	}
	if a.key = getenv("KI_BASIS_API_KEY"); a.key == "" {
		a.key = user.Key
	}
	if a.key == "" {
		a.key = readAdminKey(dir)
	}
	if a.key == "" {
		return a, fmt.Errorf("keine Zugangsdaten gefunden. Melden Sie sich einmalig mit „ki-basis login“ an, "+
			"oder setzen Sie KI_BASIS_API_KEY (Dashboard, Bereich „API-Schlüssel“), "+
			"oder starten Sie den Befehl %s, damit die Zugangsdatei in %s gelesen werden kann", elevateHint(), dir)
	}
	a.caPath = getenv("KI_BASIS_CA")
	if a.caPath == "" {
		a.caPath = user.CAFile
	}
	a.explicitCA = a.caPath != ""
	if !a.explicitCA {
		a.caPath = filepath.Join(dir, "pki", "ca.crt")
	}
	return a, nil
}

// cliConnect connects with the data of resolveAccess. TLS is always verified; without a CA file only an explicit
// address may fall back to the system trust store.
func cliConnect(dir string, getenv func(string) string, warn io.Writer) (*cliConn, error) {
	a, err := resolveAccess(dir, getenv, warn)
	if err != nil {
		return nil, err
	}
	return a.connect()
}

func (a cliAccess) connect() (*cliConn, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if raw, err := os.ReadFile(a.caPath); err == nil {
		if tlsConfig.RootCAs, err = pki.Roots(raw); err != nil {
			return nil, fmt.Errorf("das CA-Zertifikat %s ist ungültig", a.caPath)
		}
	} else if !a.explicitURL || a.explicitCA {
		return nil, fmt.Errorf("CA-Zertifikat nicht lesbar (%s). Setzen Sie KI_BASIS_CA auf die CA-Datei "+
			"(Dashboard, „Im Netzwerk freigeben“, „CA-Zertifikat herunterladen“), melden Sie sich mit „ki-basis login --ca <datei>“ an "+
			"oder starten Sie den Befehl %s", a.caPath, elevateHint())
	}
	// No overall timeout: answers stream for minutes. Cancellation comes from the request context.
	transport := &http.Transport{TLSClientConfig: tlsConfig, TLSHandshakeTimeout: 10 * time.Second}
	// A redirect must never carry the key to another address.
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &cliConn{base: a.base, key: a.key, client: client}, nil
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
