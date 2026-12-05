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
	// A release is newer than its own pre-release; two pre-releases compare as text.
	return o.pre != "" && (c.pre == "" || c.pre > o.pre)
}

// Status is the dashboard view of the update check.
type Status struct {
	Configured bool      `json:"configured"` // manifest URL and public key are available
	Enabled    bool      `json:"enabled"`
	Current    string    `json:"current"`
	Available  bool      `json:"available"`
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

	mu      sync.Mutex
	last    time.Time
	latest  *Manifest
	lastErr string
}

// NewChecker returns a checker that only follows https redirects.
func NewChecker(current, key string) *Checker {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		if r.URL.Scheme != "https" {
			return errors.New("redirect ohne https")
		}
		return nil
	}}
	return &Checker{Client: client, Now: time.Now, Current: current, Key: key}
}

// Check returns the status. Without a key or URL, or when disabled, it does no network access.
func (c *Checker) Check(ctx context.Context, manifestURL string, enabled, force bool) Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Status{Configured: c.Key != "" && manifestURL != "", Enabled: enabled, Current: c.Current}
	if !st.Configured || !enabled {
		return st
	}
	if c.last.IsZero() || force || c.Now().Sub(c.last) >= Interval {
		c.last = c.Now()
		c.latest, c.lastErr = nil, ""
		if m, err := c.fetch(ctx, manifestURL); err != nil {
			c.lastErr = err.Error()
		} else {
			c.latest = &m
		}
	}
	st.CheckedAt, st.Error, st.Latest = c.last.Unix(), c.lastErr, c.latest
	st.Available = c.latest != nil && Newer(c.latest.Version, c.Current)
	return st
}

func (c *Checker) fetch(ctx context.Context, manifestURL string) (Manifest, error) {
	if !strings.HasPrefix(manifestURL, "https://") {
		return Manifest{}, errors.New("Manifest-URL ohne https")
	}
	raw, err := c.get(ctx, manifestURL)
	if err != nil {
		return Manifest{}, err
	}
	sig, err := c.get(ctx, manifestURL+".sig")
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
