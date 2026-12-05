package central

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"localaiserver/internal/config"
	"localaiserver/internal/pki"
	"localaiserver/internal/store"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	settingNetwork = "network"
	maxNetHosts    = 16
	maxHostLen     = 253
)

var errInvalidNetwork = errors.New("invalid network settings")

// networkSetting is the persisted exposure choice; it is not part of config.json.
type networkSetting struct {
	Exposed bool     `json:"exposed"`
	Port    int      `json:"port"`
	Hosts   []string `json:"hosts"`
}

// networkView is the GET/POST response of the network settings endpoint.
type networkView struct {
	Mode        string   `json:"mode"`
	Exposed     bool     `json:"exposed"`
	Port        int      `json:"port"`
	Hosts       []string `json:"hosts"`
	Suggestions []string `json:"suggestions"`
	URLs        []string `json:"urls"`
	CAPEM       string   `json:"ca_pem"`
	CAExpiresAt string   `json:"ca_expires_at,omitempty"`
}

// listenFromSetting applies the stored exposure to the configured listen address.
func listenFromSetting(cfg config.Config) string {
	raw, ok := store.ReadSetting(cfg.Database, settingNetwork)
	var s networkSetting
	if !ok || json.Unmarshal([]byte(raw), &s) != nil || s.Port < 1 || s.Port > 65535 {
		return cfg.Listen
	}
	return listenAddress(s.Exposed, s.Port)
}

func listenAddress(exposed bool, port int) string {
	host := "127.0.0.1"
	if exposed {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// validateNetwork normalizes hosts and rejects anything that cannot be a certificate SAN.
func validateNetwork(in networkSetting, currentPort int) (networkSetting, error) {
	if in.Port == 0 {
		in.Port = currentPort
	}
	if in.Port < 1 || in.Port > 65535 || len(in.Hosts) > maxNetHosts {
		return in, errInvalidNetwork
	}
	hosts := make([]string, 0, len(in.Hosts))
	for _, h := range in.Hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if !validHost(h) {
			return in, errInvalidNetwork
		}
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	if in.Exposed && len(hosts) == 0 {
		return in, errInvalidNetwork
	}
	in.Hosts = hosts
	return in, nil
}

func validHost(h string) bool {
	if ip := net.ParseIP(h); ip != nil {
		return !ip.IsUnspecified() && !ip.IsMulticast()
	}
	if h == "" || len(h) > maxHostLen {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if !validLabel(label) {
			return false
		}
	}
	return true
}

func validLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for _, r := range l {
		if r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}

// applyNetwork reissues the certificate, moves the API listener and persists the choice. The
// setting is stored last so a failed bind leaves the previous state in place.
func (c *central) applyNetwork(ctx context.Context, in networkSetting, actor string) error {
	c.netMu.Lock()
	defer c.netMu.Unlock()
	previous := c.api.address()
	if in.Exposed {
		if err := c.reissueCertificate(in.Hosts); err != nil {
			return fmt.Errorf("reissue gateway certificate: %w", err)
		}
	}
	if err := c.api.rebind(listenAddress(in.Exposed, in.Port)); err != nil {
		return err
	}
	if c.uiHandler.Load() != nil {
		if err := c.refreshUIBackend(c.api.address()); err != nil {
			return err
		}
	}
	raw, _ := json.Marshal(in)
	if err := c.store.SetSetting(ctx, settingNetwork, string(raw), actor); err != nil {
		_ = c.api.rebind(previous)
		return fmt.Errorf("persist network setting: %w", err)
	}
	return nil
}

func (c *central) reissueCertificate(hosts []string) error {
	// pki.ReissueGateway writes gateway.crt/gateway.key next to the CA; the live pair must come from the same files.
	if filepath.Base(c.cfg.TLSCert) != "gateway.crt" || filepath.Base(c.cfg.TLSKey) != "gateway.key" ||
		filepath.Dir(c.cfg.TLSCert) != filepath.Dir(c.cfg.TLSKey) {
		return errors.New("TLS-Zertifikat und -Schlüssel müssen gateway.crt und gateway.key im PKI-Verzeichnis sein")
	}
	if err := pki.ReissueGateway(filepath.Dir(c.cfg.TLSCert), hosts); err != nil {
		return err
	}
	pair, err := tls.LoadX509KeyPair(c.cfg.TLSCert, c.cfg.TLSKey)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return err
	}
	c.certs.Store(&pair)
	c.ctl.SetGatewayCertificate(&pair, leaf)
	return nil
}

// networkState describes the current exposure for the dashboard.
func (c *central) networkState(ctx context.Context) networkView {
	host, portText, _ := net.SplitHostPort(c.api.address())
	port, _ := strconv.Atoi(portText)
	v := networkView{Mode: "file", Exposed: !config.IsLoopback(host), Port: port, Hosts: c.certificateHosts()}
	if c.managed {
		v.Mode = "managed"
		if raw, ok, _ := c.store.Setting(ctx, settingNetwork); ok {
			var s networkSetting
			if json.Unmarshal([]byte(raw), &s) == nil && len(s.Hosts) > 0 {
				v.Hosts = s.Hosts
			}
		}
	}
	v.Suggestions = interfaceSuggestions()
	v.URLs = []string{"https://" + net.JoinHostPort("127.0.0.1", portText)}
	if v.Exposed {
		v.URLs = v.URLs[:0]
		for _, h := range v.Hosts {
			v.URLs = append(v.URLs, "https://"+net.JoinHostPort(h, portText))
		}
	}
	if data, err := os.ReadFile(c.cfg.ControlCACert); err == nil {
		v.CAPEM = string(data)
		if block, _ := pem.Decode(data); block != nil {
			if ca, err := x509.ParseCertificate(block.Bytes); err == nil {
				v.CAExpiresAt = ca.NotAfter.UTC().Format(time.RFC3339)
			}
		}
	}
	return v
}

// certificateHosts lists the non-loopback names the live certificate covers.
func (c *central) certificateHosts() []string {
	hosts := []string{}
	pair := c.certs.Load()
	if pair == nil || len(pair.Certificate) == 0 {
		return hosts
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return hosts
	}
	for _, ip := range cert.IPAddresses {
		if !ip.IsLoopback() {
			hosts = append(hosts, ip.String())
		}
	}
	for _, name := range cert.DNSNames {
		if name != "localhost" {
			hosts = append(hosts, name)
		}
	}
	return hosts
}

// interfaceSuggestions lists addresses of this machine other clients can reach, plus its name.
func interfaceSuggestions() []string {
	out := []string{}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() && !n.IP.IsLinkLocalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	if name, err := os.Hostname(); err == nil && validHost(strings.ToLower(name)) {
		out = append(out, strings.ToLower(name))
	}
	return out
}
