package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataDirFor(t *testing.T) {
	t.Parallel()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		name, goos, role string
		env              map[string]string
		want             string
	}{
		{"windows zentrale", "windows", roleZentrale, map[string]string{"ProgramData": `D:\PD`}, `D:\PD\KI-Basis\Zentrale`},
		{"windows agent fallback", "windows", roleAgent, nil, `C:\ProgramData\KI-Basis\Agent`},
		{"linux zentrale", "linux", roleZentrale, nil, "/var/lib/ki-basis/zentrale"},
		{"linux agent", "linux", roleAgent, nil, "/var/lib/ki-basis/agent"},
		{"darwin zentrale", "darwin", roleZentrale, nil, "/Library/Application Support/KI-Basis/Zentrale"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := dataDirFor(c.goos, c.role, env(c.env)); got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}

// packagedFiles maps shipped service definitions to the text the program itself generates for
// the package install paths, so the two cannot drift apart.
func packagedFiles() map[string]string {
	const exe = "/usr/bin/ki-basis"
	const macExe = "/usr/local/bin/ki-basis" // /usr/bin is read-only on macOS
	return map[string]string{
		"../../packaging/linux/ki-basis-zentrale.service": zentraleUnit(exe, "/var/lib/ki-basis/zentrale"),
		"../../packaging/linux/ki-basis-agent.service":    agentUnit(exe, "/var/lib/ki-basis/agent", defaultAgentPort, true),
		"../../packaging/macos/de.ki-basis.zentrale.plist": launchdPlist(roleZentrale, macExe,
			"/Library/Application Support/KI-Basis/Zentrale", macUser),
		"../../packaging/macos/de.ki-basis.agent.plist": launchdPlist(roleAgent, macExe,
			"/Library/Application Support/KI-Basis/Agent", macUser),
	}
}

// macUser mirrors the account created by packaging/macos/scripts/postinstall.
const macUser = "_kibasis"

func TestPackagedServiceFilesMatchGenerator(t *testing.T) {
	for path, want := range packagedFiles() {
		if os.Getenv("KI_BASIS_UPDATE_PACKAGING") == "1" {
			if err := os.WriteFile(path, []byte(want), 0644); err != nil {
				t.Fatal(err)
			}
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s differs from generated text", path)
		}
	}
}

func TestUnitText(t *testing.T) {
	t.Parallel()
	unit := zentraleUnit("/opt/ki basis/ki-basis", "/var/lib/x%y")
	for _, want := range []string{
		unitMarker, "User=ki-basis", "StateDirectory=ki-basis", `ExecStart="/opt/ki basis/ki-basis" service run zentrale --dir "/var/lib/x%%y"`,
		"NoNewPrivileges=true",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("zentrale unit lacks %q", want)
		}
	}
	legacy := agentUnit("/x/ki-basis", "/d", 3100, false)
	if strings.Contains(legacy, "User=") || !strings.Contains(legacy, agentExecPrefix("/x/ki-basis", "/d")+"3100") {
		t.Fatal("legacy agent unit changed shape")
	}
	if strings.Contains(agentUnit("/x", "/d", 3100, true), "SupplementaryGroups") {
		t.Fatal("packaged agent unit must leave GPU groups to the drop-in")
	}
}

func TestLaunchdPlistEscapesArguments(t *testing.T) {
	t.Parallel()
	p := launchdPlist(roleAgent, "/a&b/ki-basis", "/d<e>", "")
	if !strings.Contains(p, "<string>/a&amp;b/ki-basis</string>") || !strings.Contains(p, "&lt;e&gt;") {
		t.Fatalf("arguments not escaped:\n%s", p)
	}
	if strings.Contains(p, "UserName") {
		t.Fatal("empty user must not emit UserName")
	}
	if !strings.Contains(p, "<string>de.ki-basis.agent</string>") {
		t.Fatal("label missing")
	}
}

func TestMigrateLegacyRewritesPaths(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "zentrale")
	cfg := map[string]any{
		"listen": "127.0.0.1:8443", "database": filepath.Join(src, "gateway.db"), "tls_cert": filepath.Join(src, "pki", "gateway.crt"),
		"timeout_seconds": 0,
	}
	raw, _ := json.Marshal(cfg)
	files := map[string]string{"config.json": string(raw), "gateway.db": "db", "access.json": "{}", "pki/ca.key": "secret"}
	for name, content := range files {
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrateLegacy(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "pki", "ca.key")); err != nil || string(b) != "secret" {
		t.Fatalf("ca.key not copied: %v", err)
	}
	var got map[string]any
	moved, _ := os.ReadFile(filepath.Join(dst, "config.json"))
	if err := json.Unmarshal(moved, &got); err != nil {
		t.Fatal(err)
	}
	if got["database"] != filepath.Join(dst, "gateway.db") || got["tls_cert"] != filepath.Join(dst, "pki", "gateway.crt") {
		t.Fatalf("paths not rewritten: %v", got)
	}
	if got["timeout_seconds"] != float64(0) {
		t.Fatal("other fields must stay as written")
	}
	if _, err := os.Stat(filepath.Join(src, "config.json")); err != nil {
		t.Fatal("source must stay untouched")
	}
	if migrateLegacy(src, dst) == nil {
		t.Fatal("second migration must refuse to overwrite")
	}
}

func TestDashboardURL(t *testing.T) {
	dir := t.TempDir()
	if got := dashboardURL(dir); got != "http://127.0.0.1:3000" {
		t.Fatalf("default: %s", got)
	}
	key := "kb_" + strings.Repeat("a", 64)
	if err := os.WriteFile(filepath.Join(dir, "access.json"), []byte(`{"key":"`+key+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got := dashboardURL(dir)
	fragment := strings.TrimPrefix(got, "http://127.0.0.1:3000/#access=")
	decoded, err := base64.RawURLEncoding.DecodeString(fragment)
	if err != nil || !strings.Contains(string(decoded), key) {
		t.Fatalf("access fragment missing: %s", got)
	}
}
