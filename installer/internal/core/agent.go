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

// ModelsDir is where the agent keeps downloaded model files (core:
// settings.json "models", by default <dir>/models). They are large and can
// be downloaded again, so backups leave them out.
func (a Agent) ModelsDir() string {
	raw, err := os.ReadFile(filepath.Join(a.Dir, "settings.json"))
	if err == nil {
		var settings struct {
			Models string `json:"models"`
		}
		if json.Unmarshal(raw, &settings) == nil && filepath.IsAbs(settings.Models) {
			return filepath.Clean(settings.Models)
		}
	}
	return filepath.Join(a.Dir, "models")
}

// Enrolled reports whether the agent has an identity.
func (a Agent) Enrolled() bool {
	_, err := os.Stat(filepath.Join(a.Dir, "agent.json"))
	return err == nil
}

// Enrollment is what the installer needs to know about an enrolled agent.
// Only these fields are read from agent.json, which also holds the agent's
// private key.
type Enrollment struct {
	NodeID  string // the server name in the Zentrale
	Gateway string // the Zentrale the agent connects to
}

// Enrollment reads the agent's identity.
func (a Agent) Enrollment() (Enrollment, error) {
	raw, err := os.ReadFile(filepath.Join(a.Dir, "agent.json"))
	if err != nil {
		return Enrollment{}, err
	}
	var state struct {
		Gateway  string `json:"gateway"`
		Identity struct {
			Node struct {
				ID string `json:"id"`
			} `json:"node"`
		} `json:"identity"`
	}
	if err := json.Unmarshal(raw, &state); err != nil || state.Identity.Node.ID == "" {
		return Enrollment{}, errors.New("agent.json holds no node ID")
	}
	return Enrollment{NodeID: state.Identity.Node.ID, Gateway: state.Gateway}, nil
}

// UILink opens the running agent's interface, signed in with its session
// token in the fragment, as the core itself opens it.
func (a Agent) UILink() (string, error) {
	session, err := a.session()
	if err != nil {
		return "", err
	}
	return strings.TrimRight(session.URL, "/") + "/#" + session.Token, nil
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

type agentSession struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// session reads .ui-session.json and checks that it points to this computer.
func (a Agent) session() (agentSession, error) {
	var session agentSession
	raw, err := os.ReadFile(filepath.Join(a.Dir, ".ui-session.json"))
	if os.IsNotExist(err) {
		return session, errNoSession
	}
	if err != nil {
		return session, err
	}
	if err := json.Unmarshal(raw, &session); err != nil {
		return session, fmt.Errorf(".ui-session.json: %w", err)
	}
	u, err := url.Parse(session.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return session, errors.New(".ui-session.json does not point to a local agent")
	}
	return session, nil
}

func (a Agent) sessionRequest(ctx context.Context, method, path string) (*http.Response, error) {
	session, err := a.session()
	if err != nil {
		return nil, err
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
