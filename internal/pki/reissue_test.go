package pki

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReissueGatewayKeepsCAAndUnionsHosts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Init(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	caBefore, _ := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err := ReissueGateway(dir, []string{"192.168.7.9", "box.lan"}); err != nil {
		t.Fatal(err)
	}
	if err := ReissueGateway(dir, []string{"10.0.0.5"}); err != nil {
		t.Fatal(err)
	}
	caAfter, _ := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if string(caBefore) != string(caAfter) {
		t.Fatal("CA changed")
	}
	pem, _ := os.ReadFile(filepath.Join(dir, "gateway.crt"))
	cert := parse(t, pem)
	for _, host := range []string{"127.0.0.1", "localhost", "192.168.7.9", "box.lan", "10.0.0.5"} {
		if cert.VerifyHostname(host) != nil {
			t.Fatalf("certificate does not cover %s", host)
		}
	}
	info, err := os.Stat(filepath.Join(dir, "gateway.key"))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) { // Windows has no POSIX modes
		t.Fatalf("key mode %v %v", info, err)
	}
}
