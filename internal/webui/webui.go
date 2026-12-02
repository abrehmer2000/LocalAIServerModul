// Package webui serves a dependency-free status interface. Credentials stay in browser memory.
package webui

import (
	"embed"
	"encoding/json"
	"localaiserver/internal/catalog"
	"net/http"
	"regexp"
	"strings"
)

//go:embed assets/*
var assets embed.FS

// uiAsset matches the file names servable under /ui/; it excludes path separators and traversal.
var uiAsset = regexp.MustCompile(`^[a-z0-9-]+\.(js|css)$`)

// Handler serves the dashboard page, its scripts and styles, and the model profile.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setDashboardHeaders(w)
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/model-profile" {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == "GET" {
				_ = json.NewEncoder(w).Encode(catalog.Default())
			}
			return
		}
		file, contentType := dashboardAsset(r.URL.Path)
		if file == "" {
			http.NotFound(w, r)
			return
		}
		data, err := assets.ReadFile("assets/" + file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		if r.Method == "GET" {
			_, _ = w.Write(data)
		}
	})
}

func setDashboardHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; "+
		"img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
}

// dashboardAsset maps a request path to an embedded file and content type; an empty file means not found.
func dashboardAsset(path string) (file, contentType string) {
	switch path {
	case "/":
		return "index.html", "text/html; charset=utf-8"
	case "/app.js":
		return "app.js", "text/javascript; charset=utf-8"
	case "/style.css":
		return "style.css", "text/css; charset=utf-8"
	}
	name, ok := strings.CutPrefix(path, "/ui/")
	if !ok || !uiAsset.MatchString(name) {
		return "", ""
	}
	if strings.HasSuffix(name, ".css") {
		return "ui/" + name, "text/css; charset=utf-8"
	}
	return "ui/" + name, "text/javascript; charset=utf-8"
}

// AgentHandler serves the agent assistant page and script with restrictive asset headers; it reuses the dashboard style sheet.
func AgentHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serveAgentAsset(w, r, "agent.html", "text/html; charset=utf-8")
		case "/agent.js":
			serveAgentAsset(w, r, "agent.js", "text/javascript; charset=utf-8")
		case "/style.css":
			Handler().ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}
func serveAgentAsset(w http.ResponseWriter, r *http.Request, name, kind string) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; object-src "+
		"'none'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != "GET" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		http.Error(w, "asset unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", kind)
	_, _ = w.Write(data)
}
