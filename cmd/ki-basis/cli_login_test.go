package main

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func init() {
	// No test may touch the real configuration of the developer running it.
	empty, _ := os.MkdirTemp("", "ki-basis-test-config")
	userConfigDir = func() (string, error) { return empty, nil }
}

// useConfigDir points the per-user access file to a fresh directory and returns the path of access.json.
func useConfigDir(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	old := userConfigDir
	userConfigDir = func() (string, error) { return base, nil }
	t.Cleanup(func() { userConfigDir = old })
	return filepath.Join(base, "ki-basis", "access.json")
}

func writeAccess(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func noEnv(string) string { return "" }

func TestConnectSearchOrder(t *testing.T) {
	path := useConfigDir(t)
	dir := t.TempDir()
	writeAccess(t, filepath.Join(dir, "access.json"), `{"key":"kb_install"}`, 0o600)
	// Installation directory only.
	a, err := resolveAccess(dir, noEnv, io.Discard)
	if err != nil || a.key != "kb_install" || a.explicitURL {
		t.Fatalf("installation: %+v %v", a, err)
	}
	// The user file beats the installation.
	writeAccess(t, path, `{"url":"https://zentrale.example:8443/","api_key":"kb_user","ca_file":"/x/ca.pem"}`, 0o600)
	a, err = resolveAccess(dir, noEnv, io.Discard)
	if err != nil || a.key != "kb_user" || a.base != "https://zentrale.example:8443" || a.caPath != "/x/ca.pem" || !a.explicitCA {
		t.Fatalf("user file: %+v %v", a, err)
	}
	// Environment variables beat the user file.
	env := map[string]string{"KI_BASIS_API_KEY": "kb_env", "KI_BASIS_URL": "https://env.example:1"}
	a, err = resolveAccess(dir, func(k string) string { return env[k] }, io.Discard)
	if err != nil || a.key != "kb_env" || a.base != "https://env.example:1" {
		t.Fatalf("environment: %+v %v", a, err)
	}
}

func TestUserFileWithOpenPermissionsIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows nutzt das Benutzerprofil statt Dateirechten")
	}
	path := useConfigDir(t)
	writeAccess(t, path, `{"api_key":"kb_user"}`, 0o644)
	_, err := resolveAccess(t.TempDir(), noEnv, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "für andere Benutzer lesbar") || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("open permissions: %v", err)
	}
}

func TestMissingUserFileHintsAtLogin(t *testing.T) {
	useConfigDir(t)
	_, err := cliConnect(t.TempDir(), noEnv, io.Discard)
	if err == nil || !strings.HasPrefix(err.Error(), "keine Zugangsdaten gefunden. Melden Sie sich einmalig mit „ki-basis login“") {
		t.Fatalf("hint: %v", err)
	}
}

// loginServer answers /v1/models only for the one key it knows.
func loginServer(t *testing.T, key string) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"invalid_api_key"}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.crt")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(ca, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, ca
}

func TestLoginSavesOnlyAfterSuccessfulCheck(t *testing.T) {
	path := useConfigDir(t)
	srv, ca := loginServer(t, "kb_good")
	login := func(key string) error {
		env := loginEnv{in: strings.NewReader(key + "\n"), out: io.Discard, errOut: io.Discard, getenv: noEnv}
		return doLogin(context.Background(), loginOpts{url: srv.URL, ca: ca}, env)
	}
	if err := login("kb_bad"); err == nil || !strings.Contains(err.Error(), "nicht gespeichert") {
		t.Fatalf("401 must fail: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("nothing may be saved after a rejected key: %v", err)
	}
	if err := login("kb_good"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	// The saved file works for the client commands, with the CA copy beside it.
	conn, err := cliConnect(t.TempDir(), noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if conn.base != srv.URL || conn.key != "kb_good" {
		t.Fatalf("connection %+v", conn)
	}
	if err = conn.callJSON(context.Background(), "GET", "/v1/models", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(filepath.Dir(path), "ca.pem")); err != nil {
		t.Fatal(err)
	}
	// logout removes everything; a second logout is harmless.
	var out strings.Builder
	if err = doLogout(&out); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("access.json must be gone: %v", err)
	}
	out.Reset()
	if err = doLogout(&out); err != nil || !strings.Contains(out.String(), "keine gespeicherten") {
		t.Fatalf("second logout: %q %v", out.String(), err)
	}
}

func TestEnvLinesPerShell(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	acc := cliAccess{base: "https://zentrale:8443", key: "kb_it's", caPath: ca}
	want := map[string][]string{
		"bash": {"export OPENAI_BASE_URL='https://zentrale:8443/v1'", `export OPENAI_API_KEY='kb_it'\''s'`,
			"export OLLAMA_HOST='https://zentrale:8443'", "export SSL_CERT_FILE='" + ca + "'", "export NODE_EXTRA_CA_CERTS='" + ca + "'"},
		"powershell": {"$env:OPENAI_BASE_URL = 'https://zentrale:8443/v1'", "$env:OPENAI_API_KEY = 'kb_it''s'",
			"$env:OLLAMA_HOST = 'https://zentrale:8443'", "$env:SSL_CERT_FILE = '" + ca + "'"},
		"cmd": {"set OPENAI_BASE_URL=https://zentrale:8443/v1", "set OPENAI_API_KEY=kb_it's", "set OLLAMA_HOST=https://zentrale:8443",
			"set NODE_EXTRA_CA_CERTS=" + ca},
	}
	for shell, lines := range want {
		got, err := envLines(acc, shell)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			if !strings.Contains("\n"+got, "\n"+l+"\n") {
				t.Errorf("%s: missing line %q in\n%s", shell, l, got)
			}
		}
	}
	if _, err := envLines(acc, "fish"); err == nil {
		t.Fatal("unknown shell must fail")
	}
	acc.caPath = filepath.Join(t.TempDir(), "missing.pem")
	if got, _ := envLines(acc, "bash"); strings.Contains(got, "SSL_CERT_FILE") {
		t.Fatalf("no CA lines without a CA file:\n%s", got)
	}
}
