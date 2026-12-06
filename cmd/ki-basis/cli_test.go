package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	app.in, app.interactive = strings.NewReader("eins\n\nzwei\n/bye\nnie\n"), true
	if err := app.run(context.Background(), "m", ""); err != nil {
		t.Fatal(err)
	}
	if out.String() != ">>> A1\n>>> >>> A2\n>>> " {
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
	return map[string]http.HandlerFunc{"POST /admin/hub/resolve": jsonReply(candidate), "POST /admin/hub/approve": jsonReply(candidate),
		"POST /admin/models/repo-q4_k_m/deploy": jsonReply(`{"status":"starting","node_id":"n1"}`),
		"GET /admin/models/repo-q4_k_m/status":  jsonReply(`{"servers":[{"node_id":"n1","state":"running"}]}`)}
}

func TestPullAsksAndApprovesTheShownSHA(t *testing.T) {
	app, out, bodies := fakeZentrale(t, hubRoutes())
	app.in = strings.NewReader("j\n")
	if err := app.pull(context.Background(), "hf.co/konto/repo:Q4_K_M", cliOpts{}); err != nil {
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
	if err := app.pull(context.Background(), "hf.co/konto/repo", cliOpts{}); err == nil {
		t.Fatal("declined pull must fail")
	}
	if len((*bodies)["/admin/hub/approve"]) != 0 {
		t.Fatal("approve was sent without confirmation")
	}
	app, _, bodies = fakeZentrale(t, hubRoutes())
	if err := app.pull(context.Background(), "hf.co/konto/repo", cliOpts{yes: true}); err != nil || len((*bodies)["/admin/hub/approve"]) != 1 {
		t.Fatalf("--yes must skip the question: %v", err)
	}
}

func TestPullCatalogNameDeploysAndWaitsUntilReady(t *testing.T) {
	polls := 0
	states := []string{`{"node_id":"n0","state":"running"}`, // another server: not ours
		`{"node_id":"n2","state":"waiting_for_agent"}`, `{"node_id":"n2","state":"downloading","downloaded":1,"total":4000000000}`,
		`{"node_id":"n2","state":"downloading","downloaded":2000000000,"total":4000000000}`, `{"node_id":"n2","state":"standby"}`}
	app, out, bodies := fakeZentrale(t, map[string]http.HandlerFunc{
		"POST /admin/models/gemma-4-e4b/deploy": jsonReply(`{"status":"waiting_for_agent","node_id":"n2"}`),
		"GET /admin/models/gemma-4-e4b/status": func(w http.ResponseWriter, _ *http.Request) {
			polls++
			_, _ = io.WriteString(w, `{"servers":[`+states[0]+`,`+states[min(polls, len(states)-1)]+`]}`)
		}})
	if err := app.pull(context.Background(), "gemma-4-e4b", cliOpts{device: "buero-pc"}); err != nil {
		t.Fatal(err)
	}
	var sent map[string]string
	_ = json.Unmarshal([]byte((*bodies)["/admin/models/gemma-4-e4b/deploy"][0]), &sent)
	if sent["device"] != "buero-pc" || sent["approve_sha256"] != "" {
		t.Fatalf("deploy request %v", sent)
	}
	for _, part := range []string{"Wartet auf den Server", "Lädt herunter: 0 % von 4,0 GB", "Lädt herunter: 50 %",
		"ki-basis run gemma-4-e4b"} {
		if !strings.Contains(out.String(), part) {
			t.Fatalf("pull output lacks %q:\n%s", part, out.String())
		}
	}
}

func TestPullListsServersWhenOneMustBeChosen(t *testing.T) {
	conflict := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":"device_required","devices":["buero-pc","labor"]}`)
	}
	app, _, _ := fakeZentrale(t, map[string]http.HandlerFunc{"POST /admin/models/gemma-4-e4b/deploy": conflict})
	errOut := &bytes.Buffer{}
	app.errOut = errOut
	err := app.pull(context.Background(), "gemma-4-e4b", cliOpts{})
	if err == nil || !strings.Contains(err.Error(), "--geraet") || !strings.Contains(errOut.String(), "labor") {
		t.Fatalf("device_required must name the flag and list the servers: %v / %s", err, errOut)
	}
}

func TestPullReportsFailedDeployAndApproveOnlyStops(t *testing.T) {
	routes := hubRoutes()
	routes["GET /admin/models/repo-q4_k_m/status"] = jsonReply(`{"servers":[{"node_id":"n1","state":"error","error":"hash_mismatch"}]}`)
	app, _, bodies := fakeZentrale(t, routes)
	err := app.pull(context.Background(), "hf.co/konto/repo", cliOpts{yes: true})
	if err == nil || !strings.Contains(err.Error(), "hash_mismatch") {
		t.Fatalf("a failed deploy must fail pull: %v", err)
	}
	var sent map[string]string
	_ = json.Unmarshal([]byte((*bodies)["/admin/models/repo-q4_k_m/deploy"][0]), &sent)
	if sent["approve_sha256"] != hubSHA {
		t.Fatalf("deploy must carry the approved SHA: %v", sent)
	}
	app, _, bodies = fakeZentrale(t, hubRoutes())
	if err := app.pull(context.Background(), "hf.co/konto/repo", cliOpts{yes: true, approveOnly: true}); err != nil ||
		len((*bodies)["/admin/models/repo-q4_k_m/deploy"]) != 0 {
		t.Fatalf("--nur-freigeben must not deploy: %v", err)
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
	if err := app.pull(context.Background(), "hf.co/k/r", cliOpts{yes: true}); err == nil || !strings.Contains(err.Error(), "--datei") ||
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
	conn, err := cliConnect(dir, func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.callJSON(context.Background(), "GET", "/api/tags", nil, nil); err != nil {
		t.Fatalf("request with the installation CA: %v", err)
	}
	// A certificate the CA does not vouch for must be refused, never skipped.
	env = map[string]string{"KI_BASIS_URL": srv.URL, "KI_BASIS_API_KEY": testKey}
	conn, err = cliConnect(t.TempDir(), func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.callJSON(context.Background(), "GET", "/api/tags", nil, nil); err == nil || !strings.Contains(err.Error(), "Zertifikat") {
		t.Fatalf("foreign certificate must be rejected with a hint: %v", err)
	}
}

func TestConnectExplainsMissingCredentials(t *testing.T) {
	empty := func(string) string { return "" }
	if _, err := cliConnect(t.TempDir(), empty, io.Discard); err == nil || !strings.Contains(err.Error(), "KI_BASIS_API_KEY") ||
		!strings.Contains(err.Error(), "ki-basis login") {
		t.Fatalf("missing key: %v", err)
	}
	env := map[string]string{"KI_BASIS_API_KEY": testKey}
	getenv := func(k string) string { return env[k] }
	if _, err := cliConnect(t.TempDir(), getenv, io.Discard); err == nil || !strings.Contains(err.Error(), "KI_BASIS_CA") {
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

func chatDone(text string) string {
	return `{"message":{"role":"assistant","content":"` + text + `"},"done":true}` + "\n"
}

// userContents lists the user messages of a recorded /api/chat request.
func userContents(t *testing.T, body string) []string {
	t.Helper()
	var req struct{ Messages []chatMessage }
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range req.Messages {
		out = append(out, m.Role+":"+m.Content)
	}
	return out
}

func TestPullAsksForUnknownLicense(t *testing.T) {
	routes := func() map[string]http.HandlerFunc {
		body := `{"profile":{"license":"unbekannt"},"model":{"id":"r-q4","repository":"k/r","filename":"r.gguf","commit":"` +
			strings.Repeat("b", 40) + `","sha256":"` + hubSHA + `","size":1}}`
		return map[string]http.HandlerFunc{"POST /admin/hub/resolve": jsonReply(body), "POST /admin/hub/approve": jsonReply(body)}
	}
	approved := func(bodies *map[string][]string) string {
		if got := (*bodies)["/admin/hub/approve"]; len(got) == 1 {
			return got[0]
		}
		return ""
	}
	ref := "hf.co/k/r"
	app, out, bodies := fakeZentrale(t, routes())
	app.in = strings.NewReader("j\nj\n")
	err := app.pull(context.Background(), ref, cliOpts{approveOnly: true})
	if err != nil || !strings.Contains(approved(bodies), `"accept_unknown_license":true`) {
		t.Fatalf("both answers yes: %v %s", err, approved(bodies))
	}
	if !strings.Contains(out.String(), "Lizenz unbekannt – trotzdem freigeben? [j/N]") {
		t.Fatalf("no licence question:\n%s", out.String())
	}
	app, _, bodies = fakeZentrale(t, routes())
	app.in = strings.NewReader("j\nn\n")
	if err := app.pull(context.Background(), ref, cliOpts{}); err == nil || approved(bodies) != "" {
		t.Fatalf("declined licence must not approve: %v", err)
	}
	app, _, bodies = fakeZentrale(t, routes())
	if err := app.pull(context.Background(), ref, cliOpts{yes: true}); err == nil || !strings.Contains(err.Error(), "--lizenz-unbekannt-ok") ||
		approved(bodies) != "" {
		t.Fatalf("--yes alone must not confirm an unknown licence: %v", err)
	}
	app, _, bodies = fakeZentrale(t, routes())
	if err := app.pull(context.Background(), ref, cliOpts{yes: true, licenseOK: true, approveOnly: true}); err != nil ||
		!strings.Contains(approved(bodies), `"accept_unknown_license":true`) {
		t.Fatalf("--yes with the flag: %v", err)
	}
}

func TestHubErrorCodesHaveGermanTexts(t *testing.T) {
	for _, code := range []string{"hub_license_unconfirmed", "hub_private", "hub_quant_mismatch", "hub_model_in_use", "hub_models_disabled"} {
		err := parseCLIError(409, []byte(`{"error":"`+code+`"}`))
		if err.code != code || strings.HasPrefix(err.Error(), "Die Zentrale hat") {
			t.Errorf("%s: %v", code, err)
		}
	}
}

func TestInterruptEndsOnlyTheAnswer(t *testing.T) {
	started := make(chan struct{})
	var mu sync.Mutex
	var bodies []string
	chat := func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		if n > 1 {
			_, _ = io.WriteString(w, chatDone("zweite"))
			return
		}
		_, _ = io.WriteString(w, `{"message":{"content":"halbe"},"done":false}`+"\n")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done() // the client gave up
	}
	app, out, _ := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(`{}`), "POST /api/chat": chat})
	app.interactive, app.sigs = true, make(chan os.Signal, 1)
	app.in = strings.NewReader("eins\nzwei\n/bye\n")
	go func() {
		<-started
		app.sigs <- os.Interrupt
	}()
	if err := app.run(context.Background(), "m", ""); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || strings.Contains(bodies[1], "eins") || strings.Contains(bodies[1], "halbe") {
		t.Fatalf("an interrupted answer must not enter the history: %v", bodies)
	}
	if !strings.Contains(out.String(), "zweite") {
		t.Fatalf("the session must go on after Ctrl+C: %q", out.String())
	}
}

func TestInterruptAtPromptKeepsSessionAndShowsHint(t *testing.T) {
	loaded := make(chan struct{})
	app, out, _ := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
		close(loaded)
	}})
	pr, pw := io.Pipe()
	defer pw.Close()
	app.interactive, app.sigs, app.in = true, make(chan os.Signal, 1), pr
	go func() {
		<-loaded
		time.Sleep(100 * time.Millisecond) // the prompt is waiting by now
		app.sigs <- os.Interrupt
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(pw, "/bye\n") // the session still reads input
	}()
	done := make(chan error, 1)
	go func() { done <- app.run(context.Background(), "m", "") }()
	select {
	case err := <-done:
		if err != nil || !strings.Contains(out.String(), "Zum Beenden /bye oder Strg+D") {
			t.Fatalf("err %v, output %q", err, out.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session did not go on after Ctrl+C")
	}
}

func TestInterruptDuringQuestionAnswersNo(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(app *cliApp) error
	}{
		{"pull", func(app *cliApp) error { return app.pull(context.Background(), "hf.co/konto/repo", cliOpts{}) }},
		{"rm", func(app *cliApp) error { return app.remove(context.Background(), "r-q4", false) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := hubRoutes()
			app, out, bodies := fakeZentrale(t, routes)
			pr, pw := io.Pipe() // no answer ever arrives
			defer pw.Close()
			app.in, app.sigs = pr, make(chan os.Signal, 1)
			app.sigs <- os.Interrupt
			done := make(chan error, 1)
			go func() { done <- tc.run(app) }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(out.String(), "abgebrochen") {
					t.Fatalf("err %v, output %q", err, out.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Ctrl+C did not end the question")
			}
			if len((*bodies)["/admin/hub/approve"]) != 0 {
				t.Fatal("approved after Ctrl+C")
			}
		})
	}
}

func TestDeployFindsServerByDeviceAfterNewNodeID(t *testing.T) {
	app, out, _ := fakeZentrale(t, map[string]http.HandlerFunc{
		"POST /admin/models/gemma-4-e4b/deploy": jsonReply(`{"status":"waiting_for_agent","node_id":"old","device":"dev-1"}`),
		"GET /admin/models/gemma-4-e4b/status": jsonReply(`{"servers":[{"device":"dev-9","node_id":"x","state":"error","error":"fremd"},` +
			`{"device":"dev-1","node_id":"new","state":"running"}]}`)})
	app.pollEvery = time.Millisecond
	if err := app.pull(context.Background(), "gemma-4-e4b", cliOpts{}); err != nil || !strings.Contains(out.String(), "Bereit.") {
		t.Fatalf("err %v, output %q", err, out.String())
	}
}

func TestDeployGivesUpWithoutProgress(t *testing.T) {
	app, _, _ := fakeZentrale(t, map[string]http.HandlerFunc{
		"POST /admin/models/gemma-4-e4b/deploy": jsonReply(`{"status":"waiting_for_agent","node_id":"n","device":"d"}`),
		"GET /admin/models/gemma-4-e4b/status":  jsonReply(`{"servers":[{"device":"d","node_id":"n","state":"waiting_for_agent"}]}`)})
	app.pollEvery, app.stallLimit = time.Millisecond, 30*time.Millisecond
	app.now = time.Now
	err := app.pull(context.Background(), "gemma-4-e4b", cliOpts{})
	if err == nil || !strings.Contains(err.Error(), "Dashboard") {
		t.Fatalf("err = %v", err)
	}
}

func TestIncompleteStreamIsNotKept(t *testing.T) {
	n := 0
	chat := func(w http.ResponseWriter, _ *http.Request) {
		if n++; n == 1 {
			_, _ = io.WriteString(w, `{"message":{"content":"abgeschnitten"},"done":false}`+"\n") // closed without done
			return
		}
		_, _ = io.WriteString(w, chatDone("ok"))
	}
	app, _, bodies := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(`{}`), "POST /api/chat": chat})
	app.interactive, app.in, app.errOut = true, strings.NewReader("eins\nzwei\n"), &bytes.Buffer{}
	if err := app.run(context.Background(), "m", ""); err != nil {
		t.Fatal(err)
	}
	if got := userContents(t, (*bodies)["/api/chat"][1]); len(got) != 1 || got[0] != "user:zwei" {
		t.Fatalf("history after an incomplete answer: %v", got)
	}
}

func TestRunReadsPipedStdinAsOnePrompt(t *testing.T) {
	for _, c := range []struct{ prompt, stdin, want string }{
		{"", "Zeile 1\nZeile 2\n", "Zeile 1\nZeile 2"},
		{"Fasse zusammen", "Text\nmehr\n", "Fasse zusammen\n\nText\nmehr"},
		{"Nur Prompt", "", "Nur Prompt"},
	} {
		app, _, bodies := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(`{}`),
			"POST /api/chat": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, chatDone("a")) }})
		app.in = strings.NewReader(c.stdin)
		if err := app.run(context.Background(), "m", c.prompt); err != nil {
			t.Fatal(err)
		}
		if got := userContents(t, (*bodies)["/api/chat"][0]); len(got) != 1 || got[0] != "user:"+c.want {
			t.Errorf("prompt %q stdin %q: sent %q, want %q", c.prompt, c.stdin, got, c.want)
		}
	}
	app, _, _ := fakeZentrale(t, nil)
	if err := app.run(context.Background(), "m", ""); err == nil {
		t.Fatal("no prompt and empty stdin must be an error")
	}
}

func TestRunMultilineBlock(t *testing.T) {
	app, _, bodies := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(`{}`),
		"POST /api/chat": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, chatDone("a")) }})
	app.interactive = true
	app.in = strings.NewReader("\"\"\"Erste\nzweite\ndritte\"\"\"\n\"\"\"einzeilig\"\"\"\n")
	if err := app.run(context.Background(), "m", ""); err != nil {
		t.Fatal(err)
	}
	requests := (*bodies)["/api/chat"]
	if len(requests) != 2 {
		t.Fatalf("%d requests", len(requests))
	}
	if got := userContents(t, requests[0]); got[0] != "user:Erste\nzweite\ndritte" {
		t.Fatalf("block: %q", got)
	}
	if got := userContents(t, requests[1]); got[len(got)-1] != "user:einzeilig" {
		t.Fatalf("one-line block: %q", got)
	}
}

func TestConnectRequiresHTTPSExceptLoopback(t *testing.T) {
	connect := func(url string) (string, error) {
		warn := &bytes.Buffer{}
		env := map[string]string{"KI_BASIS_URL": url, "KI_BASIS_API_KEY": testKey}
		_, err := cliConnect(t.TempDir(), func(k string) string { return env[k] }, warn)
		return warn.String(), err
	}
	for _, url := range []string{"http://zentrale.example:8443", "http://10.0.0.5", "ftp://127.0.0.1", "zentrale:8443"} {
		if _, err := connect(url); err == nil || !strings.Contains(err.Error(), "https") && !strings.Contains(err.Error(), "Adresse") {
			t.Errorf("%s must be refused: %v", url, err)
		}
	}
	for _, url := range []string{"http://127.0.0.1:8443", "http://localhost:8443", "http://[::1]:8443"} {
		if warn, err := connect(url); err != nil || !strings.Contains(warn, "Warnung") {
			t.Errorf("%s: loopback http needs a warning, got %q / %v", url, warn, err)
		}
	}
	if warn, err := connect("https://127.0.0.1:8443"); err != nil && !strings.Contains(err.Error(), "CA") || warn != "" {
		t.Errorf("https must not warn: %q %v", warn, err)
	}
}

func TestArgumentsAfterDoubleDashAreNotFlags(t *testing.T) {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	yes := flags.Bool("yes", false, "")
	pos, err := parseInterspersed(flags, []string{"m", "--", "--yes", "-1", "plus"})
	if err != nil || *yes || strings.Join(pos, "|") != "m|--yes|-1|plus" {
		t.Fatalf("pos %v yes %v err %v", pos, *yes, err)
	}
	if err = cliCommand("ls")([]string{"--yes"}); err == nil {
		t.Fatal("ls must reject --yes")
	}
	if err = cliCommand("rm")([]string{"--datei", "x", "m"}); err == nil {
		t.Fatal("rm must reject --datei")
	}
}

func TestStopReportsTheResult(t *testing.T) {
	for answer, want := range map[string]string{
		`{"ki_unload":"unloaded"}`:           "Entladen: m",
		`{"ki_unload":"in_use_by_others"}`:   "bleibt geladen: andere nutzen es gerade",
		`{"ki_unload":"ignored_keep_alive"}`: "bleibt geladen: keep_alive",
		`{"ki_unload":"rate_limited"}`:       "Bitte kurz warten",
		`{"ki_unload":"not_loaded"}`:         "war nicht geladen",
		`{"done_reason":"unload"}`:           "Entladen angefordert: m",
	} {
		app, out, _ := fakeZentrale(t, map[string]http.HandlerFunc{"POST /api/generate": jsonReply(answer)})
		if err := app.stop(context.Background(), "m"); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("%s: %q (%v), want %q", answer, out.String(), err, want)
		}
	}
}

func TestRemoveAsksAndListsUsers(t *testing.T) {
	removed := 0
	routes := map[string]http.HandlerFunc{"DELETE /admin/hub/r-q4": func(w http.ResponseWriter, _ *http.Request) {
		removed++
		_, _ = io.WriteString(w, `{"removed":"r-q4"}`)
	}}
	app, out, _ := fakeZentrale(t, routes)
	app.in = strings.NewReader("n\n")
	if err := app.remove(context.Background(), "r-q4", false); err == nil || removed != 0 {
		t.Fatalf("declined rm must not delete: %v", err)
	}
	app.in, app.inBuf = strings.NewReader("j\n"), nil
	err := app.remove(context.Background(), "r-q4", false)
	if err != nil || removed != 1 || !strings.Contains(out.String(), "Entfernt: r-q4") {
		t.Fatalf("rm: %v %d %q", err, removed, out.String())
	}
	if err := app.remove(context.Background(), "r-q4", true); err != nil || removed != 2 {
		t.Fatalf("--yes: %v", err)
	}
	routes["DELETE /admin/hub/r-q4"] = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(409)
		_, _ = io.WriteString(w, `{"error":"hub_model_in_use","used_by":["server-1","server-2"]}`)
	}
	users := &bytes.Buffer{}
	app.errOut = users
	if err := app.remove(context.Background(), "r-q4", true); err == nil || !strings.Contains(err.Error(), "verwendet") ||
		!strings.Contains(users.String(), "server-2") {
		t.Fatalf("in use: %v / %q", err, users.String())
	}
}

func TestShowCombinesServedDataAndCatalogEntry(t *testing.T) {
	routes := map[string]http.HandlerFunc{
		"POST /api/show": jsonReply(`{"capabilities":["completion","vision"],"model_info":{"general.context_length":32768}}`),
		"GET /admin/overview": jsonReply(`{"catalog":[{"alias":"r-q4","source":"huggingface","repository":"k/r","filename":"r.gguf",` +
			`"commit":"` + strings.Repeat("b", 40) + `","sha256":"` + hubSHA + `","license":"mit","quantization":"Q4 · GGUF"},` +
			`{"alias":"other","source":"x"}]}`),
	}
	app, out, _ := fakeZentrale(t, routes)
	if err := app.show(context.Background(), "r-q4:latest"); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Bibliothek (Hugging Face)", "k/r", "r.gguf", hubSHA, strings.Repeat("b", 40), "32768", "vision"} {
		if !strings.Contains(out.String(), part) {
			t.Fatalf("show lacks %q:\n%s", part, out.String())
		}
	}
	delete(routes, "GET /admin/overview") // a non-admin key still gets the served data
	app, out, _ = fakeZentrale(t, routes)
	if err := app.show(context.Background(), "r-q4"); err != nil || !strings.Contains(out.String(), "32768") {
		t.Fatalf("show without admin: %v %q", err, out.String())
	}
}

// roundTrip lets a test answer without a network, so it decides exactly when bytes arrive.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// errorAfterCancel delivers a first chunk, then waits for the client's cancel and only then the error frame the
// Zentrale writes when a client goes away; a reader can still see that frame before the connection closes.
type errorAfterCancel struct {
	ctx   context.Context
	sigs  chan os.Signal
	parts []string
}

func (r *errorAfterCancel) Read(p []byte) (int, error) {
	if len(r.parts) == 0 {
		return 0, io.EOF
	}
	if len(r.parts) == 1 {
		r.sigs <- os.Interrupt
		<-r.ctx.Done()
	}
	n := copy(p, r.parts[0])
	r.parts = r.parts[1:]
	return n, nil
}

func TestCtrlCIsNoErrorWhenTheZentraleAnswersWithAnErrorFrame(t *testing.T) {
	sigs := make(chan os.Signal, 1)
	out := &bytes.Buffer{}
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		body := `{"done":true}` + "\n"
		if r.URL.Path == "/api/chat" {
			body = ""
		}
		var reader io.Reader = strings.NewReader(body)
		if r.URL.Path == "/api/chat" {
			reader = &errorAfterCancel{ctx: r.Context(), sigs: sigs, parts: []string{
				`{"message":{"content":"Es war einmal"},"done":false}` + "\n", `{"error":"Inferenz-Stream unterbrochen"}` + "\n"}}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(reader), Request: r}, nil
	})
	app := &cliApp{conn: &cliConn{base: "https://zentrale.test", key: testKey, client: &http.Client{Transport: transport}},
		in: strings.NewReader(""), out: out, errOut: io.Discard, sigs: sigs, now: time.Now, loadHint: time.Hour}
	err := app.run(context.Background(), "m", "Erzähl etwas")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Ctrl+C must end the answer quietly, got %v", err)
	}
	if !strings.Contains(out.String(), "Es war einmal") {
		t.Fatalf("the answer so far must stay visible: %q", out.String())
	}
}
