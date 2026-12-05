// Package update checks a signed release manifest and reports whether a newer version exists.
// It only reads (one GET for the manifest, one for its signature); nothing is installed.
package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Interval is the minimum time between automatic checks.
const Interval = 24 * time.Hour

const maxBody = 1 << 20

// Asset is one downloadable package.
type Asset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// Manifest is the signed release description. Asset keys: windows-msi, macos-pkg, linux-amd64-deb, linux-arm64-deb.
type Manifest struct {
	Version   string           `json:"version"`
	Published string           `json:"published"`
	NotesURL  string           `json:"notes_url"`
	Assets    map[string]Asset `json:"assets"`
}

// Verify checks the detached Ed25519 signature (base64 text) of raw against the base64 public key.
func Verify(raw, sig []byte, publicKey string) error {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKey))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("kein gültiger öffentlicher Schlüssel")
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(key, raw, s) {
		return errors.New("die Signatur stimmt nicht")
	}
	return nil
}

// Parse decodes a manifest and rejects links that are not https, so the dashboard never renders other schemes.
func Parse(raw []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, errors.New("Manifest unlesbar")
	}
	if _, ok := parseVersion(m.Version); !ok {
		return m, errors.New("Manifest ohne gültige Version")
	}
	links := []string{m.NotesURL}
	for _, a := range m.Assets {
		links = append(links, a.URL)
	}
	for _, l := range links {
		if u, err := url.Parse(l); l != "" && (err != nil || u.Scheme != "https") {
			return m, errors.New("Manifest enthält einen Link ohne https")
		}
	}
	return m, nil
}

type version struct {
	num [3]int
	pre string
}

func parseVersion(s string) (v version, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	s, _, _ = strings.Cut(s, "+") // build metadata never affects precedence
	s, v.pre, _ = strings.Cut(s, "-")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v.num[i] = n
	}
	return v, true
}

// precedes reports whether pre-release a sorts before b (semver 11.4: numeric parts numerically, rc.9 < rc.10).
func precedes(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] == y[i] {
			continue
		}
		n, errX := strconv.Atoi(x[i])
		m, errY := strconv.Atoi(y[i])
		switch {
		case errX == nil && errY == nil:
			return n < m
		case errX == nil: // numeric identifiers rank below alphanumeric ones
			return true
		case errY == nil:
			return false
		}
		return x[i] < y[i]
	}
	return len(x) < len(y)
}

// Newer reports whether candidate is a higher semantic version than current. Unparsable
// versions (such as "dev") never count as newer or older.
func Newer(candidate, current string) bool {
	c, ok1 := parseVersion(candidate)
	o, ok2 := parseVersion(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range c.num {
		if c.num[i] != o.num[i] {
			return c.num[i] > o.num[i]
		}
	}
	// A release is newer than its own pre-release.
	if c.pre == "" || o.pre == "" {
		return o.pre != "" && c.pre == ""
	}
	return precedes(o.pre, c.pre)
}

// StaleAfter is the manifest age from which the dashboard warns: an old but validly signed manifest
// can be replayed by whoever controls the network path, hiding newer releases.
const StaleAfter = 60 * 24 * time.Hour

// Status is the dashboard view of the update check.
type Status struct {
	Configured bool      `json:"configured"` // manifest URL and public key are available
	Enabled    bool      `json:"enabled"`
	URL        string    `json:"url"`   // custom manifest URL of the setting ("" = built-in default), echoed for the UI
	Proxy      string    `json:"proxy"` // optional proxy URL of the setting
	Current    string    `json:"current"`
	Available  bool      `json:"available"`
	Stale      bool      `json:"stale"` // the manifest's published date is older than StaleAfter
	Latest     *Manifest `json:"latest,omitempty"`
	CheckedAt  int64     `json:"checked_at,omitempty"` // Unix seconds of the last attempt
	Error      string    `json:"error,omitempty"`
}

// Checker fetches and verifies the manifest, at most once per Interval unless forced.
type Checker struct {
	Client  *http.Client
	Now     func() time.Time
	Current string
	Key     string

	mu       sync.Mutex
	proxy    string // proxy of the fetch in progress; read by the transport
	source   string // manifest URL + proxy the cached result belongs to
	last     time.Time
	latest   *Manifest
	lastErr  string
	inflight chan struct{} // closed when the running fetch has stored its result
}

// NewChecker returns a checker that only follows https redirects. A Windows service has no proxy
// environment, so an explicit proxy can be given per check; otherwise the environment applies.
func NewChecker(current, key string) *Checker {
	c := &Checker{Now: time.Now, Current: current, Key: key}
	c.Client = &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{Proxy: func(r *http.Request) (*url.URL, error) {
			c.mu.Lock()
			p := c.proxy
			c.mu.Unlock()
			if u, err := url.Parse(p); p != "" && err == nil {
				return u, nil
			}
			return http.ProxyFromEnvironment(r)
		}},
		CheckRedirect: func(r *http.Request, _ []*http.Request) error {
			if r.URL.Scheme != "https" {
				return errors.New("redirect ohne https")
			}
			return nil
		},
	}
	return c
}

// Check returns the status. Without a key or URL, or when disabled, it does no network access. The fetch runs
// without holding the lock and independent of ctx, so a closed page cannot cache a failure for a day.
func (c *Checker) Check(ctx context.Context, manifestURL, proxy string, enabled, force bool) Status {
	st := Status{Configured: c.Key != "" && manifestURL != "", Enabled: enabled, Current: c.Current}
	if !st.Configured || !enabled {
		return st
	}
	source := manifestURL + "\n" + proxy
	c.mu.Lock()
	if c.source != source || c.last.IsZero() || force || c.Now().Sub(c.last) >= Interval {
		if wait := c.inflight; wait != nil { // share the running fetch instead of sending a second one
			c.mu.Unlock()
			select {
			case <-wait:
			case <-ctx.Done():
			}
			c.mu.Lock()
		} else {
			c.refresh(manifestURL, proxy, source)
		}
	}
	defer c.mu.Unlock()
	if c.source != source { // ctx ended while a fetch for another source was running
		return st
	}
	st.CheckedAt, st.Error, st.Latest = c.last.Unix(), c.lastErr, c.latest
	st.Available = c.latest != nil && Newer(c.latest.Version, c.Current)
	st.Stale = c.latest != nil && c.stale(c.latest.Published)
	return st
}

// refresh fetches and stores the result. It is called and returns with c.mu held, but releases it during the I/O.
func (c *Checker) refresh(manifestURL, proxy, source string) {
	c.inflight, c.proxy = make(chan struct{}), proxy
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	m, err := c.fetch(ctx, manifestURL)
	cancel()
	c.mu.Lock()
	c.source, c.last, c.latest, c.lastErr = source, c.Now(), nil, ""
	if err != nil {
		c.lastErr = err.Error()
	} else {
		c.latest = &m
	}
	close(c.inflight)
	c.inflight = nil
}

func (c *Checker) stale(published string) bool {
	for _, layout := range []string{"2006-01-02", time.RFC3339} {
		if t, err := time.Parse(layout, published); err == nil {
			return c.Now().Sub(t) > StaleAfter
		}
	}
	return false
}

// sigURL appends ".sig" to the path so a query string stays intact.
func sigURL(manifestURL string) (string, error) {
	u, err := url.Parse(manifestURL)
	if err != nil {
		return "", errors.New("Manifest-URL ungültig")
	}
	u.Path += ".sig"
	if u.RawPath != "" {
		u.RawPath += ".sig"
	}
	return u.String(), nil
}

func (c *Checker) fetch(ctx context.Context, manifestURL string) (Manifest, error) {
	if !strings.HasPrefix(manifestURL, "https://") {
		return Manifest{}, errors.New("Manifest-URL ohne https")
	}
	sigAt, err := sigURL(manifestURL)
	if err != nil {
		return Manifest{}, err
	}
	raw, err := c.get(ctx, manifestURL)
	if err != nil {
		return Manifest{}, err
	}
	sig, err := c.get(ctx, sigAt)
	if err != nil {
		return Manifest{}, err
	}
	if err = Verify(raw, sig, c.Key); err != nil {
		return Manifest{}, err
	}
	return Parse(raw)
}

func (c *Checker) get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, errors.New("keine Verbindung zum Server")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP-Antwort %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBody))
}
