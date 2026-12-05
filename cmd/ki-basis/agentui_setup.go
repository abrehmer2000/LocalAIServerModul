package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"localaiserver/internal/agent"
	"localaiserver/internal/control"
)

func (a *localAgent) setupQuit(w http.ResponseWriter, r *http.Request) {
	writeLocalJSON(w, 200, map[string]bool{"stopping": true})
	go func() { time.Sleep(100 * time.Millisecond); a.stop() }()
}

func (a *localAgent) setupSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: a.cookie, Value: a.token, Path: "/setup/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeLocalJSON(w, 200, map[string]bool{"authenticated": true})
}

func (a *localAgent) setupStatus(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	result := map[string]any{
		"connected":      a.runner != nil,
		"settings":       a.settings,
		"tunnel":         a.tunnelStatus(),
		"data_directory": a.dir,
		"restart_mode":   readRestartMode(a.dir),
	}
	if a.runner != nil {
		s, e := agent.Load(filepath.Join(a.dir, "agent.json"))
		if e != nil {
			writeLocalJSON(w, 500, map[string]string{"error": "identity_unavailable"})
			return
		}
		result["node_id"] = s.Identity.Node.ID
		result["report"] = a.runner.Manager.Report()
		mode, backend, version := a.runner.Manager.RuntimeSource()
		result["runtime"] = map[string]string{"mode": mode, "backend": backend, "version": version}
	}
	if embed := a.embedRunner(); embed != nil {
		if es, e := agent.Load(a.embeddingState()); e == nil {
			result["embedding"] = map[string]any{"node_id": es.Identity.Node.ID, "report": embed.Manager.Report()}
		}
	}
	writeLocalJSON(w, 200, result)
}

func (a *localAgent) setupCheck(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defaults, registered := a.settings, a.runner != nil
	a.mu.Unlock()
	var in struct {
		Settings agentSettings   `json:"settings"`
		Bundle   *control.Bundle `json:"bundle,omitempty"`
	}
	if !decodeBody(w, r, 64<<10, &in) {
		writeLocalJSON(w, 400, map[string]string{"error": "invalid_request"})
		return
	}
	writeLocalJSON(w, 200, inspectSetup(r.Context(), resolveSettings(in.Settings, defaults), in.Bundle, registered))
}

type connectRequest struct {
	Bundle   control.Bundle `json:"bundle"`
	Settings agentSettings  `json:"settings"`
}

func (a *localAgent) setupConnect(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runner != nil {
		writeLocalJSON(w, 409, map[string]string{"error": "already_connected"})
		return
	}
	if err := a.connect(w, r); err != nil {
		writeAPIError(w, err)
		return
	}
	writeLocalJSON(w, 201, map[string]bool{"connected": true})
}

// connect requires a.mu to be held.
func (a *localAgent) connect(w http.ResponseWriter, r *http.Request) *apiError {
	var in connectRequest
	if !decodeBody(w, r, 64<<10, &in) || in.Bundle.Version != 1 {
		return newAPIError(400, "invalid_connection_file")
	}
	expiry, e := time.Parse(time.RFC3339, in.Bundle.Expires)
	if e != nil || !time.Now().Before(expiry) {
		return newAPIError(400, "connection_file_expired")
	}
	settings, err := a.resolveConnectSettings(in.Settings)
	if err != nil {
		return err
	}
	if err = a.joinCentral(r.Context(), in.Bundle, filepath.Join(a.dir, "agent.json")); err != nil {
		return err
	}
	return a.persistAndStart(settings)
}

func (a *localAgent) resolveConnectSettings(s agentSettings) (agentSettings, *apiError) {
	if s.Engine == "" {
		s.Engine = a.settings.Engine
	}
	if s.Models == "" {
		s.Models = a.settings.Models
	}
	if s.Binary == "" {
		s.Binary = a.settings.Binary
	}
	if agent.ValidateEngineURL(s.Engine) != nil {
		return s, newAPIError(400, "invalid_engine_address")
	}
	if s.Binary != "" {
		if !filepath.IsAbs(s.Binary) {
			return s, newAPIError(400, "absolute_binary_path_required")
		}
		if _, e := os.Stat(s.Binary); e != nil {
			return s, newAPIError(400, "engine_binary_not_found")
		}
	}
	if s.ExistingModel == "" {
		s.ExistingModel = a.settings.ExistingModel
	}
	if validateExistingModel(s.ExistingModel) != nil {
		return s, newAPIError(400, "existing_model_not_found")
	}
	models, e := filepath.Abs(s.Models)
	if e != nil {
		return s, newAPIError(400, "invalid_model_directory")
	}
	s.Models = models
	return s, nil
}

// joinCentral keeps the CA on disk only for the duration of the enrollment call.
func (a *localAgent) joinCentral(ctx context.Context, b control.Bundle, identity string) *apiError {
	ca := filepath.Join(a.dir, "join-ca.crt")
	if os.WriteFile(ca, []byte(b.CA), 0600) != nil {
		return newAPIError(500, "storage_failed")
	}
	defer os.Remove(ca)
	joinCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if agent.Join(joinCtx, b.Gateway, b.Token, ca, identity) != nil {
		return newAPIError(502, "enrollment_failed_check_address_certificate_and_code")
	}
	return nil
}

// persistAndStart requires a.mu to be held.
func (a *localAgent) persistAndStart(s agentSettings) *apiError {
	a.settings = s
	data, _ := json.Marshal(s)
	if writePrivate(filepath.Join(a.dir, "settings.json"), data) != nil {
		return newAPIError(500, "settings_storage_failed")
	}
	if a.start() != nil {
		return newAPIError(500, "agent_start_failed")
	}
	return nil
}

func (a *localAgent) setupSettings(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var next agentSettings
	if !decodeBody(w, r, 16<<10, &next) || agent.ValidateEngineURL(next.Engine) != nil || !filepath.IsAbs(next.Models) {
		writeLocalJSON(w, 400, map[string]string{"error": "invalid_settings"})
		return
	}
	if err := validateSettingsUpdate(next); err != nil {
		writeAPIError(w, err)
		return
	}
	if err := a.auditSettingsChange(r.Context()); err != nil {
		writeAPIError(w, err)
		return
	}
	next.EmbeddingModel = a.settings.EmbeddingModel // the setup page does not send it; saving must not drop it
	a.stopRunner()
	if err := a.persistAndStart(next); err != nil {
		writeAPIError(w, err)
		return
	}
	writeLocalJSON(w, 200, map[string]bool{"saved": true})
}

func validateSettingsUpdate(next agentSettings) *apiError {
	if next.Binary != "" {
		info, e := os.Stat(next.Binary)
		if !filepath.IsAbs(next.Binary) || e != nil || info.IsDir() {
			return newAPIError(400, "engine_binary_not_found")
		}
	}
	if validateExistingModel(next.ExistingModel) != nil {
		return newAPIError(400, "existing_model_not_found")
	}
	return nil
}

// auditSettingsChange requires a.mu to be held.
func (a *localAgent) auditSettingsChange(ctx context.Context) *apiError {
	if a.runner == nil {
		return nil
	}
	auditContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if a.runner.AuditLocal(auditContext, "settings_change_requested") != nil {
		return newAPIError(503, "management_audit_unavailable")
	}
	return nil
}
