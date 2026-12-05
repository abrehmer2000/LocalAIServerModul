package control

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"localaiserver/internal/pki"
)

// Node transports are cloned once; they must still present the gateway certificate that is current at dial time.
func TestDialPresentsRenewedGatewayCertificate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := pki.Init(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	load := func() (*tls.Certificate, *x509.Certificate) {
		pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "gateway.crt"), filepath.Join(dir, "gateway.key"))
		if err != nil {
			t.Fatal(err)
		}
		leaf, _ := x509.ParseCertificate(pair.Certificate[0])
		return &pair, leaf
	}
	s := &Service{}
	pair, leaf := load()
	s.SetGatewayCertificate(pair, leaf)
	client := &tls.Config{InsecureSkipVerify: true, GetClientCertificate: s.clientCertificate} //nolint:gosec // test server
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.TLS.PeerCertificates[0].SerialNumber.String()))
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	defer srv.Close()
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: client}}
	serial := func() string {
		resp, err := hc.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b := make([]byte, 64)
		n, _ := resp.Body.Read(b)
		return string(b[:n])
	}
	if got := serial(); got != leaf.SerialNumber.String() {
		t.Fatalf("serial %s, want %s", got, leaf.SerialNumber)
	}
	if err := pki.ReissueGateway(dir, nil); err != nil {
		t.Fatal(err)
	}
	hc.CloseIdleConnections()
	pair, renewed := load()
	s.SetGatewayCertificate(pair, renewed)
	if got := serial(); got != renewed.SerialNumber.String() || renewed.SerialNumber.Cmp(leaf.SerialNumber) == 0 {
		t.Fatalf("still presenting old certificate: %s", got)
	}
}
