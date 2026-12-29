package central

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"localaiserver/internal/config"
	"localaiserver/internal/webui"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

// BrowserHandler serves the dashboard and forwards a fixed set of read routes (and, with
// management, the admin and chat routes) to a loopback gateway origin.
func BrowserHandler(backend string, caFile string, management bool) (http.Handler, error) {
	target, err := url.Parse(backend)
	if err != nil || !validBackend(target) {
		return nil, errors.New("preview backend must be a loopback HTTP(S) origin")
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		if tc.RootCAs, err = loadRoots(caFile); err != nil {
			return nil, err
		}
	}
	proxy := newProxy(target, tc)
	ui := webui.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case management && (strings.HasPrefix(r.URL.Path, "/admin/") || r.URL.Path == "/v1/chat/completions"):
			forwardManagement(proxy, w, r)
		case strings.HasPrefix(r.URL.Path, "/v1/") && r.URL.Path != "/v1/models" && r.URL.Path != "/v1/status":
			writeUseAPIPort(w, r, target.Port())
		case r.URL.Path == "/healthz" || r.URL.Path == "/v1/models" || r.URL.Path == "/v1/status":
			forwardRead(proxy, w, r)
		default:
			ui.ServeHTTP(w, r)
		}
	}), nil
}

func validBackend(t *url.URL) bool {
	return config.IsLoopback(t.Hostname()) && (t.Scheme == "http" || t.Scheme == "https") &&
		t.Path == "" && t.RawQuery == "" && t.User == nil && t.Fragment == ""
}

func loadRoots(caFile string) (*x509.CertPool, error) {
	data, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(data) {
		return nil, errors.New("invalid preview backend CA")
	}
	return roots, nil
}

// newProxy never forwards cookies or client addresses and rejects upstream redirects.
func newProxy(target *url.URL, tc *tls.Config) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			for _, h := range []string{"Cookie", "Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				pr.Out.Header.Del(h)
			}
		},
		Transport: &http.Transport{
			Proxy:                 nil,
			TLSClientConfig:       tc,
			DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
			ResponseHeaderTimeout: 180 * time.Second,
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Set("Cache-Control", "no-store")
			resp.Header.Del("Set-Cookie")
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				return errors.New("preview backend redirects forbidden")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "gateway unavailable", http.StatusServiceUnavailable)
		},
	}
}

func forwardManagement(proxy *httputil.ReverseProxy, w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "POST" && !(r.Method == "DELETE" && deletable(r.URL.Path)) {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.RawQuery != "" {
		http.Error(w, "query not allowed", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 180*time.Second)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(185 * time.Second))
	r = r.WithContext(ctx)
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	proxy.ServeHTTP(w, r)
}

// deletable names the management resources the dashboard port may remove.
func deletable(path string) bool {
	return strings.HasPrefix(path, "/admin/hub/") || strings.HasPrefix(path, "/admin/import-leases/")
}

func forwardRead(proxy *httputil.ReverseProxy, w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" || r.URL.RawQuery != "" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	r.Body = nil
	proxy.ServeHTTP(w, r)
}

// writeUseAPIPort tells clients that the dashboard port does not serve the model API.
func writeUseAPIPort(w http.ResponseWriter, r *http.Request, port string) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	body, _ := json.Marshal(map[string]any{"error": map[string]string{
		"type": "use_api_port", "message": "API-Port verwenden: https://" + host + ":" + port,
	}})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Allow", "GET")
	w.WriteHeader(http.StatusMethodNotAllowed)
	_, _ = w.Write(body)
}
