package central

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type netFixture struct {
	dir, key string
	api      int
	ollama   int
	client   *http.Client
	stop     func()
	done     chan error
}

func startManaged(t *testing.T) *netFixture {
	t.Helper()
	dir := t.TempDir()
	f := &netFixture{dir: dir, api: freePort(t), ollama: freePort(t)}
	ready := make(chan string, 1)
	keys := make(chan string, 1)
	stop, done := startRun(t, Options{
		Dir: dir, APIPort: f.api, UIPort: freePort(t), UI: true, OllamaPort: f.ollama,
		OnReady: func(u, k string) { ready <- u; keys <- k },
	})
	f.stop, f.done = stop, done
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	f.key = <-keys
	ca, err := os.ReadFile(filepath.Join(dir, "pki", "ca.crt"))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	f.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	t.Cleanup(f.client.CloseIdleConnections)
	return f
}

func (f *netFixture) post(t *testing.T, host string, port int, body string) (int, map[string]any) {
	t.Helper()
	url := "https://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/admin/settings/network"
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.key)
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestNetworkExposureReissuesCertificateAndRebinds(t *testing.T) {
	// macOS routes only 127.0.0.1 on loopback by default; the second address is the point of the test.
	if ln, err := net.Listen("tcp", "127.0.0.2:0"); err != nil {
		t.Skip("127.0.0.2 not available:", err)
	} else {
		ln.Close()
	}
	f := startManaged(t)
	waitFor(t, "api", func() bool { return statusOK(f.client, "https://127.0.0.1:"+strconv.Itoa(f.api)+"/healthz") })
	status, view := f.post(t, "127.0.0.1", f.api, `{"exposed":true,"hosts":["127.0.0.2"," Example.LAN "]}`)
	if status != 200 || view["exposed"] != true {
		t.Fatalf("status %d view %v", status, view)
	}
	for _, host := range []string{"127.0.0.2", "127.0.0.1"} {
		if !statusOK(f.client, "https://"+net.JoinHostPort(host, strconv.Itoa(f.api))+"/healthz") {
			t.Fatalf("no TLS service on %s", host)
		}
	}
	if code, _ := f.enroll(t, "https://127.0.0.2:"+strconv.Itoa(f.api)); code != 201 {
		t.Fatalf("enrollment for the new host = %d", code)
	}
	if n := countEvents(t, filepath.Join(f.dir, "gateway.db"), "admin.settings_changed"); n != 1 {
		t.Fatalf("settings_changed events = %d", n)
	}
	status, _ = f.post(t, "127.0.0.1", f.api, `{"exposed":false}`)
	if status != 200 {
		t.Fatalf("unexpose status %d", status)
	}
	if _, err := f.client.Get("https://127.0.0.2:" + strconv.Itoa(f.api) + "/healthz"); err == nil {
		t.Fatal("still reachable on 127.0.0.2 after unexposing")
	}
}

func (f *netFixture) enroll(t *testing.T, gateway string) (int, string) {
	t.Helper()
	body := `{"id":"lan-node","gateway":"` + gateway + `"}`
	req, _ := http.NewRequest("POST", "https://127.0.0.1:"+strconv.Itoa(f.api)+"/admin/enroll", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.key)
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, ""
}

func TestNetworkRejectsInvalidAndBusy(t *testing.T) {
	f := startManaged(t)
	waitFor(t, "api", func() bool { return statusOK(f.client, "https://127.0.0.1:"+strconv.Itoa(f.api)+"/healthz") })
	for _, body := range []string{
		`{"exposed":true,"hosts":[]}`, `{"exposed":true,"hosts":["0.0.0.0"]}`, `{"exposed":true,"hosts":["*.lan"]}`,
		`{"exposed":true,"hosts":["a b"]}`, `{"exposed":false,"port":70000}`, `{"unknown":1}`,
	} {
		if status, _ := f.post(t, "127.0.0.1", f.api, body); status != 400 {
			t.Fatalf("%s -> %d", body, status)
		}
	}
	busy, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	status, out := f.post(t, "127.0.0.1", f.api, `{"exposed":true,"hosts":["127.0.0.2"],"port":`+strconv.Itoa(port)+`}`)
	if status != 409 || out["error"] != "port_in_use" {
		t.Fatalf("busy bind: %d %v", status, out)
	}
	if !statusOK(f.client, "https://127.0.0.1:"+strconv.Itoa(f.api)+"/healthz") {
		t.Fatal("old listener no longer serving after failed rebind")
	}
}

func TestNetworkFileModeIsReadOnly(t *testing.T) {
	c := &central{}
	rec := httptest.NewRecorder()
	c.postNetwork(rec, httptest.NewRequest("POST", "/admin/settings/network", bytes.NewBufferString(`{}`)))
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "managed_by_config_file") {
		t.Fatalf("file mode: %d %s", rec.Code, rec.Body.String())
	}
}

func TestExposureSurvivesRestart(t *testing.T) {
	f := startManaged(t)
	waitFor(t, "api", func() bool { return statusOK(f.client, "https://127.0.0.1:"+strconv.Itoa(f.api)+"/healthz") })
	if status, _ := f.post(t, "127.0.0.1", f.api, `{"exposed":true,"hosts":["127.0.0.2"]}`); status != 200 {
		t.Fatalf("status %d", status)
	}
	cfg, _, err := localConfiguration(f.dir, f.api+1)
	if err != nil {
		t.Fatal(err)
	}
	if got := listenFromSetting(cfg); got != "0.0.0.0:"+strconv.Itoa(f.api) {
		t.Fatalf("listen = %s", got)
	}
}
