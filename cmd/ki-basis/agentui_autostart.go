package main

import (
	"context"
	"net/http"
	"time"
)

func (a *localAgent) setupAutostart(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runner == nil {
		writeLocalJSON(w, 409, map[string]string{"error": "connect_before_autostart"})
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeBody(w, r, 1024, &in) {
		writeLocalJSON(w, 400, map[string]string{"error": "invalid_request"})
		return
	}
	action := "autostart_disable_requested"
	if in.Enabled {
		action = "autostart_enable_requested"
	}
	auditContext, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	e := a.runner.AuditLocal(auditContext, action)
	cancel()
	if e != nil {
		writeLocalJSON(w, 503, map[string]string{"error": "management_audit_unavailable"})
		return
	}
	if err := configureAutostart(a.exe, a.dir, in.Enabled); err != nil {
		writeLocalJSON(w, 409, map[string]string{"error": "autostart_unavailable_use_service_installation"})
		return
	}
	writeLocalJSON(w, 200, map[string]bool{"enabled": in.Enabled})
}
