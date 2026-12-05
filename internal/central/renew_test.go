package central

import (
	"crypto/tls"
	"crypto/x509"
	"path/filepath"
	"testing"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/control"
	"localaiserver/internal/pki"
)

func TestRenewCertificateIfDueSwapsLiveCertificate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := pki.Init(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	cert, key := filepath.Join(dir, "gateway.crt"), filepath.Join(dir, "gateway.key")
	c := &central{cfg: config.Config{TLSCert: cert, TLSKey: key}, ctl: &control.Service{}}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	c.certs.Store(&pair)
	serial := func() string {
		leaf, _ := x509.ParseCertificate(c.certs.Load().Certificate[0])
		return leaf.SerialNumber.String()
	}
	before := serial()
	c.renewCertificateIfDue(time.Hour) // the fresh one-year certificate is not due
	if serial() != before {
		t.Fatal("certificate renewed too early")
	}
	c.renewCertificateIfDue(400 * 24 * time.Hour) // a window larger than the lifetime means "due"
	if serial() == before {
		t.Fatal("certificate was not renewed")
	}
}
