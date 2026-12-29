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

func TestBrowserHandlerForwardsOnlyKnownDeletes(t *testing.T) {
	t.Parallel()
	var got []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
	}))
	defer backend.Close()
	h, err := BrowserHandler(backend.URL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/admin/hub/demo":              http.StatusOK,
		"/admin/import-leases/lease-1": http.StatusOK,
		"/admin/keys/key-1":            http.StatusMethodNotAllowed,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, path, nil))
		if rec.Code != want {
			t.Errorf("DELETE %s: status %d, want %d", path, rec.Code, want)
		}
	}
	if len(got) != 2 {
		t.Errorf("forwarded %v, want exactly the two allowed deletes", got)
	}
}
