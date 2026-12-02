package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandlerServesUIAssets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, path, contentType string
		status                  int
	}{
		{"feature script", "/ui/nodes.js", "text/javascript; charset=utf-8", http.StatusOK},
		{"scaling helpers", "/ui/scaling.js", "text/javascript; charset=utf-8", http.StatusOK},
		{"core script", "/app.js", "text/javascript; charset=utf-8", http.StatusOK},
		{"traversal", "/ui/../app.js", "", http.StatusNotFound},
		{"html not allowed", "/ui/x.html", "", http.StatusNotFound},
		{"unknown script", "/ui/missing.js", "", http.StatusNotFound},
		{"nested path", "/ui/a/b.js", "", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if tc.status != http.StatusOK {
				return
			}
			if got := rec.Header().Get("Content-Type"); got != tc.contentType {
				t.Fatalf("content type = %q, want %q", got, tc.contentType)
			}
			for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
				if rec.Header().Get(h) == "" {
					t.Fatalf("missing header %s", h)
				}
			}
		})
	}
}
