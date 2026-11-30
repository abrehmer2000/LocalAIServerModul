package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Agent is a model agent ("ki-basis agent-ui") with its data directory.
type Agent struct {
	Dir string `json:"dir"`
}

// Args is the command line that runs the agent in the background, without
// browser and without printing its setup link (core: agent-ui).
func (a Agent) Args() []string {
	return []string{"agent-ui", "--dir", a.Dir, "--open-browser=false", "--quiet-setup"}
}

// BootstrapArgs enrolls the agent with a connection file (core:
// agent-bootstrap). The core checks the setup first, consumes the one-time
// token, deletes the file and then starts the agent in the background.
func (a Agent) BootstrapArgs(connectionFile string) []string {
	return []string{"agent-bootstrap", "--dir", a.Dir, "--bundle", connectionFile}
}

// Enrolled reports whether the agent has an identity.
func (a Agent) Enrolled() bool {
	_, err := os.Stat(filepath.Join(a.Dir, "agent.json"))
	return err == nil
}

// NodeID returns the server name the agent is enrolled under. Only this
// field is read from agent.json, which also holds the agent's private key.
func (a Agent) NodeID() (string, error) {
	raw, err := os.ReadFile(filepath.Join(a.Dir, "agent.json"))
	if err != nil {
		return "", err
	}
	var state struct {
		Identity struct {
			Node struct {
				ID string `json:"id"`
			} `json:"node"`
		} `json:"identity"`
	}
	if err := json.Unmarshal(raw, &state); err != nil || state.Identity.Node.ID == "" {
		return "", errors.New("agent.json holds no node ID")
	}
	return state.Identity.Node.ID, nil
}

// StopUI asks a running agent to end through its own local interface
// (core: .ui-session.json, POST /setup/quit with X-Setup-Token). Nothing
// running is not an error. The agent ends shortly after; see UIRunning.
func (a Agent) StopUI(ctx context.Context) error {
	resp, err := a.sessionRequest(ctx, http.MethodPost, "/setup/quit")
	if errors.Is(err, errNoSession) {
		return nil
	}
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("agent refused to stop: %s", resp.Status)
	}
	return nil
}

// UIRunning reports whether an agent answers on its local interface
// (core: GET /setup/status with X-Setup-Token).
func (a Agent) UIRunning(ctx context.Context) (bool, error) {
	resp, err := a.sessionRequest(ctx, http.MethodGet, "/setup/status")
	if errors.Is(err, errNoSession) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

// errNoSession means no agent is listening: no session file, or a stale one.
var errNoSession = errors.New("no running agent")

func (a Agent) sessionRequest(ctx context.Context, method, path string) (*http.Response, error) {
	raw, err := os.ReadFile(filepath.Join(a.Dir, ".ui-session.json"))
	if os.IsNotExist(err) {
		return nil, errNoSession
	}
	if err != nil {
		return nil, err
	}
	var session struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &session); err != nil {
		return nil, fmt.Errorf(".ui-session.json: %w", err)
	}
	u, err := url.Parse(session.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return nil, errors.New(".ui-session.json does not point to a local agent")
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(session.URL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Setup-Token", session.Token)
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errNoSession // a stale session file
	}
	return resp, nil
}

var (
	invalidIDCharacters = regexp.MustCompile(`[^a-z0-9._-]+`)
	repeatedHyphens     = regexp.MustCompile(`-{2,}`)
)

// NodeID derives a readable, valid node ID (core: config.ValidID) from the
// computer's name, so that the Zentrale lists this computer recognisably.
func NodeID(hostname string) string {
	id := invalidIDCharacters.ReplaceAllString(strings.ToLower(hostname), "-")
	id = strings.Trim(repeatedHyphens.ReplaceAllString(id, "-"), "-._")
	if len(id) > 63 {
		id = strings.TrimRight(id[:63], "-._")
	}
	if id == "" {
		return "dieser-rechner"
	}
	return id
}
