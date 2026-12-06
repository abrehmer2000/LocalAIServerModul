package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testKey = "kb_test"

// fakeZentrale answers like the gateway; every request must carry the key. Bodies of POSTs are recorded per path.
func fakeZentrale(t *testing.T, routes map[string]http.HandlerFunc) (*cliApp, *bytes.Buffer, *map[string][]string) {
	t.Helper()
	bodies := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			http.Error(w, `{"error":"Gültiger API-Schlüssel als Bearer-Token erforderlich"}`, http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		bodies[r.URL.Path] = append(bodies[r.URL.Path], string(raw))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if h, ok := routes[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	out := &bytes.Buffer{}
	app := &cliApp{conn: &cliConn{base: srv.URL, key: testKey, client: srv.Client()}, in: strings.NewReader(""), out: out,
		errOut: io.Discard, now: func() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }, loadHint: time.Hour}
	return app, out, &bodies
}

func jsonReply(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
}

func TestListAndPsFormatting(t *testing.T) {
	tags := `{"models":[{"name":"gemma:latest","size":0},{"name":"qwen","size":0}]}`
	ps := `{"models":[{"name":"gemma:latest","size":4100000000,"expires_at":"2026-01-01T12:09:00Z"},` +
		`{"name":"forever","size":900000000,"expires_at":"2099-01-01T00:00:00Z"}]}`
	app, out, _ := fakeZentrale(t, map[string]http.HandlerFunc{"GET /api/tags": jsonReply(tags), "GET /api/ps": jsonReply(ps)})
	if err := app.list(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := "NAME           GRÖSSE   STATUS\ngemma:latest   4,1 GB   bereit\nqwen           -        Bereitschaft\n"
	if out.String() != want {
		t.Fatalf("ls:\n%q\nwant\n%q", out.String(), want)
	}
	out.Reset()
	if err := app.processes(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"ENTLÄDT UM", "in 9 Min.", "bleibt geladen", "900 MB"} {
		if !strings.Contains(out.String(), part) {
			t.Fatalf("ps lacks %q:\n%s", part, out.String())
		}
	}
}

func TestRunStreamsOneAnswer(t *testing.T) {
	chat := func(w http.ResponseWriter, _ *http.Request) {
		for _, c := range []string{"Es ", "war ", "einmal"} {
			_, _ = io.WriteString(w, `{"message":{"role":"assistant","content":"`+c+`"},"done":false}`+"\n")
		}
		_, _ = io.WriteString(w, `{"message":{"role":"assistant","content":""},"done":true}`+"\n")
	}
	app, out, bodies := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(`{"done":true}`), "POST /api/chat": chat})
	if err := app.run(context.Background(), "m", "Hallo"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Es war einmal\n" {
		t.Fatalf("answer %q", out.String())
	}
	if got := (*bodies)["/api/generate"][0]; !strings.Contains(got, `"model":"m"`) || strings.Contains(got, "prompt") {
		t.Fatalf("preload must be an empty request: %s", got)
	}
	if got := (*bodies)["/api/chat"][0]; !strings.Contains(got, `"stream":true`) || !strings.Contains(got, `"content":"Hallo"`) {
		t.Fatalf("chat request %s", got)
	}
}

func TestRunInteractiveKeepsHistoryAndStopsAtBye(t *testing.T) {
	n := 0
	chat := func(w http.ResponseWriter, _ *http.Request) {
		n++
		_, _ = io.WriteString(w, `{"message":{"content":"A`+string(rune('0'+n))+`"},"done":true}`+"\n")
	}
	app, out, bodies := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(`{}`), "POST /api/chat": chat})
	app.in = strings.NewReader("eins\n\nzwei\n/bye\nnie\n")
	if err := app.run(context.Background(), "m", ""); err != nil {
		t.Fatal(err)
	}
	if out.String() != "A1\nA2\n" {
		t.Fatalf("output %q", out.String())
	}
	requests := (*bodies)["/api/chat"]
	if len(requests) != 2 {
		t.Fatalf("want 2 chat requests, got %d", len(requests))
	}
	var second struct{ Messages []chatMessage }
	if err := json.Unmarshal([]byte(requests[1]), &second); err != nil || len(second.Messages) != 3 || second.Messages[1].Content != "A1" {
		t.Fatalf("history missing in %s (%v)", requests[1], err)
	}
}

func TestRunShowsLoadingHintDuringColdStart(t *testing.T) {
	slow := func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(w, `{}`)
	}
	app, _, _ := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": slow})
	hint := &bytes.Buffer{}
	app.errOut, app.loadHint = hint, 20*time.Millisecond
	if err := app.preload(context.Background(), "m"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hint.String(), "Modell wird geladen") {
		t.Fatalf("no loading hint: %q", hint.String())
	}
}

func TestStopSendsKeepAliveZero(t *testing.T) {
	app, out, bodies := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(`{"done_reason":"unload"}`)})
	if err := app.stop(context.Background(), "m"); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal([]byte((*bodies)["/api/generate"][0]), &got)
	if got["model"] != "m" || got["keep_alive"] != float64(0) || got["prompt"] != nil {
		t.Fatalf("stop request %v", got)
	}
	if !strings.Contains(out.String(), "Entladen angefordert: m") {
		t.Fatalf("output %q", out.String())
	}
}

const hubSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func hubRoutes() map[string]http.HandlerFunc {
	candidate := `{"profile":{"license":"apache-2.0"},"model":{"id":"repo-q4_k_m","repository":"konto/repo","filename":"repo-Q4_K_M.gguf",` +
		`"commit":"` + strings.Repeat("b", 40) + `","sha256":"` + hubSHA + `","size":1600000000}}`
	return map[string]http.HandlerFunc{"POST /admin/hub/resolve": jsonReply(candidate), "POST /admin/hub/approve": jsonReply(candidate)}
}

func TestPullAsksAndApprovesTheShownSHA(t *testing.T) {
	app, out, bodies := fakeZentrale(t, hubRoutes())
	app.in = strings.NewReader("j\n")
	if err := app.pull(context.Background(), "hf.co/konto/repo:Q4_K_M", "", false); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"konto/repo", "repo-Q4_K_M.gguf", "1,6 GB", hubSHA, "apache-2.0", "ungeprüft", "Freigeben? [j/N]"} {
		if !strings.Contains(out.String(), part) {
			t.Fatalf("pull output lacks %q:\n%s", part, out.String())
		}
	}
	var sent map[string]string
	_ = json.Unmarshal([]byte((*bodies)["/admin/hub/approve"][0]), &sent)
	if sent["approve_sha256"] != hubSHA || sent["commit"] != strings.Repeat("b", 40) || sent["ref"] != "hf.co/konto/repo:Q4_K_M" {
		t.Fatalf("approve request %v", sent)
	}
}

func TestPullDeclinedApprovesNothing(t *testing.T) {
	app, _, bodies := fakeZentrale(t, hubRoutes())
	app.in = strings.NewReader("\n")
	if err := app.pull(context.Background(), "hf.co/konto/repo", "", false); err == nil {
		t.Fatal("declined pull must fail")
	}
	if len((*bodies)["/admin/hub/approve"]) != 0 {
		t.Fatal("approve was sent without confirmation")
	}
	app, _, bodies = fakeZentrale(t, hubRoutes())
	if err := app.pull(context.Background(), "hf.co/konto/repo", "", true); err != nil || len((*bodies)["/admin/hub/approve"]) != 1 {
		t.Fatalf("--yes must skip the question: %v", err)
	}
}

func TestPullCatalogNameHintsAtDashboard(t *testing.T) {
	app, _, bodies := fakeZentrale(t, hubRoutes())
	err := app.pull(context.Background(), "gemma-4-e4b", "", true)
	if err == nil || !strings.Contains(err.Error(), "Dashboard") || len(*bodies) != 0 {
		t.Fatalf("catalog names need the dashboard hint without a request: %v", err)
	}
}

func TestAPIErrorsAreGerman(t *testing.T) {
	routes := map[string]http.HandlerFunc{
		"POST /admin/hub/resolve": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"error":"hub_ambiguous","files":["a.gguf","b.gguf"]}`)
		},
		"POST /api/generate": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"error":{"code":"admin_required","message":"Administrator-Schlüssel erforderlich"}}`)
		},
		"GET /api/ps": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"Modell \"x\" ist nicht freigegeben."}`)
		},
	}
	app, _, _ := fakeZentrale(t, routes)
	files := &bytes.Buffer{}
	app.errOut = files
	if err := app.pull(context.Background(), "hf.co/k/r", "", true); err == nil || !strings.Contains(err.Error(), "--datei") ||
		!strings.Contains(files.String(), "b.gguf") {
		t.Fatalf("ambiguous: %v / %q", err, files.String())
	}
	if err := app.stop(context.Background(), "m"); err == nil || !strings.Contains(err.Error(), "Administratorschlüssel") {
		t.Fatalf("admin_required: %v", err)
	}
	if err := app.processes(context.Background()); err == nil || !strings.Contains(err.Error(), "nicht freigegeben") {
		t.Fatalf("plain message: %v", err)
	}
	app.conn.key = "falsch"
	if err := app.processes(context.Background()); err == nil || !strings.Contains(err.Error(), "API-Schlüssel") {
		t.Fatalf("401: %v", err)
	}
}

func TestConnectVerifiesTLSWithInstallationCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(401)
			return
		}
		_, _ = io.WriteString(w, `{"models":[]}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.MkdirAll(filepath.Join(dir, "pki"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pki", "ca.crt"), caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "access.json"), []byte(`{"key":"`+testKey+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"KI_BASIS_URL": srv.URL}
	conn, err := cliConnect(dir, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.callJSON(context.Background(), "GET", "/api/tags", nil, nil); err != nil {
		t.Fatalf("request with the installation CA: %v", err)
	}
	// A certificate the CA does not vouch for must be refused, never skipped.
	env = map[string]string{"KI_BASIS_URL": srv.URL, "KI_BASIS_API_KEY": testKey}
	conn, err = cliConnect(t.TempDir(), func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.callJSON(context.Background(), "GET", "/api/tags", nil, nil); err == nil || !strings.Contains(err.Error(), "Zertifikat") {
		t.Fatalf("foreign certificate must be rejected with a hint: %v", err)
	}
}

func TestConnectExplainsMissingCredentials(t *testing.T) {
	empty := func(string) string { return "" }
	if _, err := cliConnect(t.TempDir(), empty); err == nil || !strings.Contains(err.Error(), "KI_BASIS_API_KEY") {
		t.Fatalf("missing key: %v", err)
	}
	env := map[string]string{"KI_BASIS_API_KEY": testKey}
	getenv := func(k string) string { return env[k] }
	if _, err := cliConnect(t.TempDir(), getenv); err == nil || !strings.Contains(err.Error(), "KI_BASIS_CA") {
		t.Fatalf("missing CA: %v", err)
	}
}

func TestLocalGatewayAddress(t *testing.T) {
	dir := t.TempDir()
	if got := localGatewayAddress(dir); got != "127.0.0.1:8443" {
		t.Fatalf("default %s", got)
	}
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"listen":"0.0.0.0:9443"}`), 0o600)
	if got := localGatewayAddress(dir); got != "127.0.0.1:9443" {
		t.Fatalf("exposed listener must be reached over loopback: %s", got)
	}
}
