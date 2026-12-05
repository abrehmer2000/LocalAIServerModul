package central

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserHandlerMessagesPointsToAPIPort(t *testing.T) {
	t.Parallel()
	h, err := BrowserHandler("http://127.0.0.1:9443", "", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/messages", "/v1/embeddings"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		req.Host = "192.0.2.2:3000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "API-Port verwenden: https://192.0.2.2:9443") {
			t.Fatalf("%s: body %q", path, rec.Body.String())
		}
	}
}

func TestBrowserHandlerHintEscapesHost(t *testing.T) {
	t.Parallel()
	h, err := BrowserHandler("http://127.0.0.1:1", "", false)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	req.Host = `a"b`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), `a"b`) {
		t.Fatalf("unescaped host: %q", rec.Body.String())
	}
}
