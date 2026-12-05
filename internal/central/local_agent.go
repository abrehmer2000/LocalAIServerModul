package central

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/event"
	"localaiserver/internal/store"
)

const (
	maxLocalAgentBody  = 4 << 10
	agentSessionFile   = ".ui-session.json"
	agentDirEnv        = "KI_AGENT_DIR"
	localAgentTimeout  = 30 * time.Second
	maxAgentReply      = 1 << 20
	agentSessionTokLen = 64
)

var (
	errNoLocalAgent  = errors.New("local agent not running")
	errAgentRejected = errors.New("local agent rejected the request")
)

// agentSession is the loopback setup address and token a running agent publishes in its private directory.
type agentSession struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// localAgentLink hands a fresh enrollment to the agent of this host. Reading the agent's 0600 session file
// is the proof of running on the same host as the same OS user; the token never leaves this process.
type localAgentLink struct {
	dirs   []string
	client *http.Client
	spawn  func(dir string) error
}

func newLocalAgentLink() *localAgentLink {
	return &localAgentLink{
		dirs:   agentDirCandidates(),
		client: &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: localAgentTimeout},
		spawn:  spawnAgent,
	}
}

// find returns the session of the first running agent whose status confirms its own directory.
func (l *localAgentLink) find(ctx context.Context) (agentSession, error) {
	for _, dir := range l.dirs {
		raw, err := os.ReadFile(filepath.Join(dir, agentSessionFile))
		if err != nil {
			continue
		}
		var s agentSession
		if json.Unmarshal(raw, &s) != nil || !validAgentSession(s) {
			continue
		}
		if st, err := l.status(ctx, s); err == nil && sameDir(st.Directory, dir) {
			return s, nil
		}
	}
	return agentSession{}, errNoLocalAgent
}

func sameDir(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	return errA == nil && errB == nil && absA == absB
}

func validAgentSession(s agentSession) bool {
	u, err := url.Parse(s.URL)
	if err != nil || len(s.Token) != agentSessionTokLen || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" {
		return false
	}
	return u.Hostname() == "127.0.0.1" && u.Port() != ""
}

type agentStatus struct {
	Connected bool   `json:"connected"`
	Directory string `json:"data_directory"`
}

func (l *localAgentLink) status(ctx context.Context, s agentSession) (agentStatus, error) {
	var st agentStatus
	res, err := l.call(ctx, s, http.MethodGet, "/setup/status", nil)
	if err != nil {
		return st, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return st, errAgentRejected
	}
	return st, json.NewDecoder(io.LimitReader(res.Body, maxAgentReply)).Decode(&st)
}

func (l *localAgentLink) call(ctx context.Context, s agentSession, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Setup-Token", s.Token)
	req.Header.Set("Content-Type", "application/json")
	return l.client.Do(req)
}

// connect posts the enrollment bundle to the agent's token-protected setup API; a model path selects the
// embedding companion (/setup/embedding) instead of the chat node.
func (l *localAgentLink) connect(ctx context.Context, s agentSession, bundle json.RawMessage, embeddingModel string) error {
	payload := map[string]any{"bundle": bundle, "settings": map[string]string{}}
	path := "/setup/connect"
	if embeddingModel != "" {
		payload, path = map[string]any{"bundle": bundle, "model": embeddingModel}, "/setup/embedding"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	res, err := l.call(ctx, s, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return errAgentRejected
	}
	return nil
}

// enableAutostart asks the agent to start with the machine; the result is shown to the admin, never fatal.
func (l *localAgentLink) enableAutostart(ctx context.Context, s agentSession) bool {
	res, err := l.call(ctx, s, http.MethodPost, "/setup/autostart", []byte(`{"enabled":true}`))
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// requireLoopbackPeer rejects every caller that is not on this host; a remote admin must not drive local files.
func requireLoopbackPeer(w http.ResponseWriter, r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if err != nil || ip == nil || !ip.IsLoopback() || r.Header.Get("X-Forwarded-For") != "" {
		writeError(w, http.StatusForbidden, "local_agent_requires_loopback")
		return false
	}
	return true
}

func (c *central) registerLocalAgentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /admin/local-agent", c.enrollLocalAgent)
	mux.HandleFunc("POST /admin/local-agent/start", c.startLocalAgent)
	mux.HandleFunc("POST /admin/local-agent/embedding", c.enrollLocalEmbedding)
	mux.HandleFunc("POST /admin/local-agent/embedding/disconnect", c.disconnectLocalEmbedding)
}

// enrollLocalAgent issues a normal enrollment and hands it to the agent of this host.
func (c *central) enrollLocalAgent(w http.ResponseWriter, r *http.Request) {
	if c.ctl == nil || !requireLoopbackPeer(w, r) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLocalAgentBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	session, err := c.agentLink.find(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "local_agent_unavailable")
		return
	}
	if st, e := c.agentLink.status(r.Context(), session); e != nil || st.Connected {
		writeError(w, http.StatusConflict, "local_agent_already_connected")
		return
	}
	rec := c.issueEnrollment(r, body)
	if rec.status != http.StatusCreated {
		relayCaptured(w, rec)
		return
	}
	c.handOver(w, r, session, rec, "")
}

// enrollLocalEmbedding adds the embedding companion node (RAG) to the already connected agent of this host.
func (c *central) enrollLocalEmbedding(w http.ResponseWriter, r *http.Request) {
	if c.ctl == nil || !requireLoopbackPeer(w, r) {
		return
	}
	var in map[string]any
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLocalAgentBody)).Decode(&in) != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	path, _ := in["model"].(string)
	if path == "" {
		writeError(w, http.StatusBadRequest, "embedding_model_required")
		return
	}
	in["model"] = catalog.LocalEmbeddingAlias
	body, _ := json.Marshal(in)
	session, err := c.agentLink.find(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "local_agent_unavailable")
		return
	}
	if st, e := c.agentLink.status(r.Context(), session); e != nil || !st.Connected {
		writeError(w, http.StatusConflict, "local_agent_not_connected")
		return
	}
	rec := c.issueEnrollment(r, body)
	if rec.status != http.StatusCreated {
		relayCaptured(w, rec)
		return
	}
	c.handOver(w, r, session, rec, path)
}

// disconnectLocalEmbedding makes the agent of this host drop the embedding companion and revokes its node.
func (c *central) disconnectLocalEmbedding(w http.ResponseWriter, r *http.Request) {
	if c.ctl == nil || !requireLoopbackPeer(w, r) {
		return
	}
	session, err := c.agentLink.find(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "local_agent_unavailable")
		return
	}
	res, err := c.agentLink.call(r.Context(), session, http.MethodPost, "/setup/embedding/disconnect", []byte("{}"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "local_agent_disconnect_failed")
		return
	}
	defer res.Body.Close()
	var answer struct {
		NodeID string `json:"node_id"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&answer) != nil {
		writeError(w, http.StatusBadGateway, "local_agent_disconnect_failed")
		return
	}
	revoked, code := false, ""
	if answer.NodeID != "" {
		revoked, code = c.revokeCompanion(r, answer.NodeID)
	}
	if code != "" { // the agent dropped the companion, but its node stays enrolled: say so instead of "ok"
		writeError(w, http.StatusBadGateway, code)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"disconnected": true, "revoked": revoked})
}

// revokeCompanion revokes node id only if it is the embedding companion of the local agent (an enrolled,
// not yet revoked device serving the local embedding alias). It returns an error code when the node could
// not be checked or revoked; an unknown or already revoked node needs nothing and is not an error.
func (c *central) revokeCompanion(r *http.Request, id string) (revoked bool, code string) {
	devices, err := c.store.Devices(r.Context())
	if err != nil {
		return false, "local_agent_revoke_not_done"
	}
	for _, d := range devices {
		if d.Node.ID != id || d.Revoked {
			continue
		}
		if d.Node.Model != catalog.LocalEmbeddingAlias {
			return false, "local_agent_node_not_companion" // never revoke a node an agent merely claims
		}
		if !c.revokeNode(r, id) {
			return false, "local_agent_revoke_failed"
		}
		return true, ""
	}
	return false, ""
}

// revokeNode runs the control plane's own revocation so a removed companion leaves no active node behind;
// a node that is unknown or already revoked (409) is as good as revoked.
func (c *central) revokeNode(r *http.Request, id string) bool {
	req := r.Clone(r.Context())
	req.Method = http.MethodPost
	req.URL = &url.URL{Path: "/admin/nodes/" + url.PathEscape(id) + "/revoke"}
	req.RequestURI = req.URL.Path
	req.Body = http.NoBody
	req.ContentLength = 0
	rec := &captured{header: http.Header{}, status: http.StatusOK}
	c.ctl.AdminHandler().ServeHTTP(rec, req)
	return rec.status == http.StatusOK || rec.status == http.StatusConflict
}

func (c *central) handOver(w http.ResponseWriter, r *http.Request, s agentSession, rec *captured, embeddingModel string) {
	var bundle struct {
		NodeID string `json:"node_id"`
	}
	_ = json.Unmarshal(rec.body.Bytes(), &bundle)
	actor := event.FromContext(r.Context()).Actor
	entry := store.Event{Type: "admin.local_agent_enrollment", NodeID: bundle.NodeID, Actor: actor, Outcome: "issued"}
	if c.store.Append(r.Context(), entry) != nil {
		writeError(w, http.StatusServiceUnavailable, "audit_unavailable")
		return
	}
	if err := c.agentLink.connect(r.Context(), s, rec.body.Bytes(), embeddingModel); err != nil {
		slog.Warn("local agent enrollment failed", "node_id", bundle.NodeID)
		writeError(w, http.StatusBadGateway, "local_agent_enrollment_failed")
		return
	}
	if embeddingModel != "" { // the companion runs inside the already autostarting agent
		writeJSON(w, http.StatusCreated, map[string]any{"node_id": bundle.NodeID})
		return
	}
	// the agent audits the autostart request itself; a failure leaves the connection intact
	autostart := c.agentLink.enableAutostart(r.Context(), s)
	writeJSON(w, http.StatusCreated, map[string]any{"node_id": bundle.NodeID, "autostart": autostart})
}

// issueEnrollment runs the control plane's own enrollment so validation and the join token stay in one place.
func (c *central) issueEnrollment(r *http.Request, body []byte) *captured {
	req := r.Clone(r.Context())
	req.URL = &url.URL{Path: "/admin/enroll"}
	req.RequestURI = "/admin/enroll"
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	rec := &captured{header: http.Header{}, status: http.StatusOK}
	c.ctl.AdminHandler().ServeHTTP(rec, req)
	return rec
}

// startLocalAgent launches the agent of this host when none answers.
func (c *central) startLocalAgent(w http.ResponseWriter, r *http.Request) {
	if !requireLoopbackPeer(w, r) {
		return
	}
	link := c.agentLink
	if _, err := link.find(r.Context()); err == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"running": true})
		return
	}
	entry := store.Event{Type: "admin.local_agent_started", Actor: event.FromContext(r.Context()).Actor, Outcome: "requested"}
	if c.store.Append(r.Context(), entry) != nil {
		writeError(w, http.StatusServiceUnavailable, "audit_unavailable")
		return
	}
	if len(link.dirs) == 0 || link.spawn(link.dirs[0]) != nil {
		writeError(w, http.StatusInternalServerError, "local_agent_start_failed")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"running": false})
}

// captured buffers one internal handler response.
type captured struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *captured) Header() http.Header         { return c.header }
func (c *captured) WriteHeader(status int)      { c.status = status }
func (c *captured) Write(p []byte) (int, error) { return c.body.Write(p) }

func relayCaptured(w http.ResponseWriter, c *captured) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(c.status)
	_, _ = w.Write(c.body.Bytes())
}
