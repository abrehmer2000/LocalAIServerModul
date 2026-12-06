package agent

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"localaiserver/internal/pki"
)

// A device certificate from the same CA that names the Zentrale's host must not pass as the Zentrale.
func TestClientAcceptsOnlyTheGatewayIdentity(t *testing.T) {
	ca, err := pki.New()
	if err != nil {
		t.Fatal(err)
	}
	serve := func(id string) int {
		keyPEM, csrPEM, err := pki.CSR()
		if err != nil {
			t.Fatal(err)
		}
		certPEM, err := ca.Sign(csrPEM, id, "127.0.0.1", id == pki.GatewayIdentity)
		if err != nil {
			t.Fatal(err)
		}
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
		srv.StartTLS()
		defer srv.Close()
		c, err := client(ca.PEM, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Get(srv.URL)
		if err != nil {
			return 0
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := serve(pki.GatewayIdentity); got != http.StatusOK {
		t.Fatalf("gateway identity refused: %d", got)
	}
	if got := serve("gpu-01"); got != 0 {
		t.Fatalf("a device certificate was accepted as the Zentrale: %d", got)
	}
}
