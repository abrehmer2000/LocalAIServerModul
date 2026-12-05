package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"localaiserver/internal/event"
	"localaiserver/internal/gateway"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const (
	settingOllama     = "ollama_access"
	defaultOllamaPort = 11434
	maxOllamaCIDRs    = 16
)

var errInvalidOllama = errors.New("invalid ollama access settings")

// ollamaSetting is the persisted opt-in for header-less Ollama tools. Off unless stored otherwise.
type ollamaSetting struct {
	Enabled bool     `json:"enabled"`
	CIDRs   []string `json:"cidrs"`
	KeyID   string   `json:"key_id"`
}

// ollamaPolicy is the parsed form the request handler reads.
type ollamaPolicy struct {
	nets  []netip.Prefix
	keyID string
}

func (p *ollamaPolicy) allows(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, n := range p.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// validateOllama normalizes the networks and requires a networks list and a usable key when enabled.
// Admin keys are refused: everybody in the networks acts as this key.
func (c *central) validateOllama(in ollamaSetting) (ollamaSetting, error) {
	if !in.Enabled {
		return ollamaSetting{CIDRs: []string{}}, nil
	}
	if len(in.CIDRs) == 0 || len(in.CIDRs) > maxOllamaCIDRs {
		return in, errInvalidOllama
	}
	nets := make([]string, 0, len(in.CIDRs))
	for _, raw := range in.CIDRs {
		p, err := netip.ParsePrefix(strings.TrimSpace(raw))
		// /0 would open the port to everyone, which is not the purpose of this setting. IPv4-mapped
		// prefixes could never match: allows() unmaps client addresses.
		if err != nil || p.Bits() == 0 || p.Addr().Is4In6() {
			return in, errInvalidOllama
		}
		nets = append(nets, p.Masked().String())
	}
	in.CIDRs = nets
	if key, ok := c.gw.Keys().ByID(in.KeyID); !ok || key.Admin {
		return in, errInvalidOllama
	}
	return in, nil
}

func (s ollamaSetting) policy() *ollamaPolicy {
	p := &ollamaPolicy{keyID: s.KeyID}
	for _, raw := range s.CIDRs {
		if n, err := netip.ParsePrefix(raw); err == nil {
			p.nets = append(p.nets, n)
		}
	}
	return p
}

func (c *central) ollamaAddress() string {
	port := defaultOllamaPort
	if c.ollamaPort > 0 {
		port = c.ollamaPort
	}
	return net.JoinHostPort("0.0.0.0", strconv.Itoa(port))
}

// loadOllama reads the stored setting; anything that is not a complete enabled setting means off.
func (c *central) loadOllama(ctx context.Context) ollamaSetting {
	raw, ok, _ := c.store.Setting(ctx, settingOllama)
	var s ollamaSetting
	if !ok || json.Unmarshal([]byte(raw), &s) != nil || !s.Enabled || len(s.CIDRs) == 0 {
		return ollamaSetting{CIDRs: []string{}}
	}
	return s
}

// startOllama brings the listener in line with s. A busy port is reported and nothing changes.
func (c *central) startOllama(s ollamaSetting) error {
	c.ollamaMu.Lock()
	defer c.ollamaMu.Unlock()
	if !s.Enabled {
		c.stopOllamaLocked()
		c.ollamaErr = ""
		return nil
	}
	if c.ollamaSrv == nil {
		ln, err := net.Listen("tcp", c.ollamaAddress())
		if err != nil {
			c.ollamaErr = "port_in_use"
			return errPortInUse
		}
		c.ollamaErr = ""
		srv := &http.Server{
			Handler:           http.HandlerFunc(c.serveOllama),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			IdleTimeout:       30 * time.Second,
			MaxHeaderBytes:    16 << 10,
		}
		c.ollamaSrv, c.ollamaLn = srv, ln
		go func() {
			err := srv.Serve(ln)
			if errors.Is(err, http.ErrServerClosed) {
				return
			}
			slog.Error("ollama listener stopped", "error", err)
			c.ollamaMu.Lock()
			defer c.ollamaMu.Unlock()
			// A deliberate stop has already replaced ollamaSrv; only an unexpected end clears the state,
			// so Running turns false and the next apply starts a fresh listener.
			if c.ollamaSrv == srv {
				c.ollamaPolicy.Store(nil)
				c.ollamaSrv, c.ollamaLn, c.ollamaErr = nil, nil, "listener_failed"
			}
		}()
	}
	c.ollamaPolicy.Store(s.policy())
	return nil
}

func (c *central) stopOllama() {
	c.ollamaMu.Lock()
	defer c.ollamaMu.Unlock()
	c.stopOllamaLocked()
}

// stopOllamaLocked refuses new connections at once; running requests finish in the background.
func (c *central) stopOllamaLocked() {
	c.ollamaPolicy.Store(nil)
	if c.ollamaSrv != nil {
		_ = c.ollamaLn.Close()
		go drain(c.ollamaSrv)
		c.ollamaSrv, c.ollamaLn = nil, nil
	}
}

// serveOllama answers only the Ollama paths and only for the allowed networks; every request
// acts as the chosen key and is attributed to the client address as sub-user.
func (c *central) serveOllama(w http.ResponseWriter, r *http.Request) {
	p := c.ollamaPolicy.Load()
	if p == nil || !p.allows(r.RemoteAddr) {
		writeOllamaError(w, http.StatusForbidden, "Zugriff aus diesem Netz nicht freigegeben")
		return
	}
	root := r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead)
	if !root && !strings.HasPrefix(r.URL.Path, "/api/") {
		writeOllamaError(w, http.StatusNotFound, "Endpunkt wird nicht unterstützt")
		return
	}
	// The port is unencrypted: a client key would travel in clear text, so it is never used.
	r.Header.Del("Authorization")
	r.Header.Del("x-api-key")
	r.Header.Set("X-User-ID", clientSubUser(r.RemoteAddr))
	if root {
		// A browser must not get the dashboard on this unencrypted port, only the Ollama probe answer.
		r.Header.Del("Accept")
	}
	c.handler.ServeHTTP(w, r.WithContext(gateway.WithFixedKey(r.Context(), p.keyID)))
}

// clientSubUser names the caller in the audit log; allows() already accepted RemoteAddr.
func clientSubUser(remote string) string {
	host, _, _ := net.SplitHostPort(remote)
	ip, _ := netip.ParseAddr(host)
	return "ip:" + ip.Unmap().WithZone("").String()
}

func writeOllamaError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ollamaView is the GET/POST response of the Ollama access endpoint.
type ollamaView struct {
	Enabled   bool       `json:"enabled"`
	Port      int        `json:"port"`
	CIDRs     []string   `json:"cidrs"`
	KeyID     string     `json:"key_id"`
	KeyActive bool       `json:"key_active"`
	Running   bool       `json:"running"`
	Error     string     `json:"error,omitempty"`
	Keys      []ollamaKV `json:"keys"`
}

type ollamaKV struct {
	ID    string `json:"id"`
	Owner string `json:"owner"`
}

func (c *central) ollamaState(ctx context.Context) ollamaView {
	s := c.loadOllama(ctx)
	v := ollamaView{Enabled: s.Enabled, Port: c.ollamaPortNumber(), CIDRs: s.CIDRs, KeyID: s.KeyID, Keys: []ollamaKV{}}
	c.ollamaMu.Lock()
	v.Running, v.Error = c.ollamaSrv != nil, c.ollamaErr
	c.ollamaMu.Unlock()
	for _, k := range c.gw.Keys().Records() {
		if !k.Admin {
			v.Keys = append(v.Keys, ollamaKV{ID: k.ID, Owner: k.Owner})
		}
		v.KeyActive = v.KeyActive || k.ID == s.KeyID
	}
	return v
}

func (c *central) ollamaPortNumber() int {
	_, port, _ := net.SplitHostPort(c.ollamaAddress())
	n, _ := strconv.Atoi(port)
	return n
}

// applyOllama starts or stops the listener first and persists last, so a busy port changes nothing.
func (c *central) applyOllama(ctx context.Context, in ollamaSetting, actor string) error {
	c.ollamaApply.Lock()
	defer c.ollamaApply.Unlock()
	prev := c.loadOllama(ctx)
	if err := c.startOllama(in); err != nil {
		return err
	}
	raw, _ := json.Marshal(in)
	if err := c.store.SetSetting(ctx, settingOllama, string(raw), actor); err != nil {
		_ = c.startOllama(prev)
		return fmt.Errorf("persist ollama setting: %w", err)
	}
	return nil
}

func (c *central) postOllama(w http.ResponseWriter, r *http.Request) {
	var in ollamaSetting
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		writeError(w, http.StatusBadRequest, "invalid_ollama_settings")
		return
	}
	in, err := c.validateOllama(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_ollama_settings")
		return
	}
	switch err = c.applyOllama(r.Context(), in, event.FromContext(r.Context()).Actor); {
	case errors.Is(err, errPortInUse):
		writeError(w, http.StatusConflict, "port_in_use")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "ollama_change_failed")
	default:
		writeJSON(w, http.StatusOK, c.ollamaState(r.Context()))
	}
}
