package webui

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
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

func TestLoginFormHasNoRequiredUserID(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	body := rec.Body.String()
	input := regexp.MustCompile(`(?s)<input\s[^>]*id="user-id"[^>]*>`).FindString(body)
	if input == "" {
		t.Fatal("user-id input missing")
	}
	if strings.Contains(input, "required") {
		t.Fatalf("user-id must stay optional: %s", input)
	}
	if !strings.Contains(body, `id="remember-key"`) || !strings.Contains(body, `id="model-choice"`) {
		t.Fatal("remember-key checkbox or model-choice container missing")
	}
}
