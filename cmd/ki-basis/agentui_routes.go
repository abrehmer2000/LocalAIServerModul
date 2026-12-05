package main

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"localaiserver/internal/webui"
)

type uiRoute struct {
	pattern string
	handler http.HandlerFunc
}

// routes is the complete token-protected setup API.
func (a *localAgent) routes() []uiRoute {
	return []uiRoute{
		{"POST /setup/quit", a.setupQuit},
		{"POST /setup/tunnel", a.connectTunnel},
		{"POST /setup/tunnel/disconnect", a.disconnectTunnel},
		{"POST /setup/tunnel/reconnect", a.reconnectTunnel},
		{"POST /setup/ssh/unlock", unlockSSHKey},
		{"POST /setup/pick-file", pickSetupFile},
		{"POST /setup/ssh/check", a.remoteCheck},
		{"POST /setup/ssh/install", a.remoteInstall},
		{"POST /setup/runtime", a.importRuntime},
		{"GET /setup/backup", a.backup},
		{"POST /setup/restore", a.restore},
		{"POST /setup/restore-central", a.restoreCentral},
		{"POST /setup/session", a.setupSession},
		{"GET /setup/status", a.setupStatus},
		{"POST /setup/check", a.setupCheck},
		{"POST /setup/connect", a.setupConnect},
		{"POST /setup/settings", a.setupSettings},
		{"POST /setup/embedding", a.setupEmbedding},
		{"POST /setup/embedding/disconnect", a.disconnectEmbedding},
		{"POST /setup/autostart", a.setupAutostart},
	}
}

// buildAPI registers the table and returns the paths that require the setup token.
func buildAPI(routes []uiRoute) (*http.ServeMux, map[string]bool) {
	api := http.NewServeMux()
	protected := map[string]bool{}
	for _, route := range routes {
		api.HandleFunc(route.pattern, route.handler)
		_, path, _ := strings.Cut(route.pattern, " ")
		protected[path] = true
	}
	return api, protected
}

// handler serves the static UI and gates the API behind host, token and origin checks.
func (a *localAgent) handler(api http.Handler, protected map[string]bool, host string) http.Handler {
	address := "http://" + host
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != host {
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		if !protected[r.URL.Path] {
			webui.AgentHandler().ServeHTTP(w, r)
			return
		}
		if status, message := a.checkSetupRequest(r, address); status != 0 {
			http.Error(w, message, status)
			return
		}
		requestCtx, cancel := context.WithCancel(r.Context())
		stopLink := context.AfterFunc(a.ctx, cancel)
		defer func() { stopLink(); cancel() }()
		api.ServeHTTP(w, r.WithContext(requestCtx))
	})
}

func (a *localAgent) checkSetupRequest(r *http.Request, address string) (int, string) {
	supplied := r.Header.Get("X-Setup-Token")
	if supplied == "" {
		if cookie, e := r.Cookie(a.cookie); e == nil {
			supplied = cookie.Value
		}
	}
	if subtle.ConstantTimeCompare([]byte(a.token), []byte(supplied)) != 1 {
		return http.StatusUnauthorized, "setup token required"
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != address {
		return http.StatusForbidden, "invalid origin"
	}
	return 0, ""
}
