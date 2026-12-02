package pki

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func parse(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()
	b, _ := pem.Decode(certPEM)
	if b == nil {
		t.Fatal("no PEM block")
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func issue(t *testing.T, a *Authority, id, host string, gateway bool) *x509.Certificate {
	t.Helper()
	_, csr, err := CSR()
	if err != nil {
		t.Fatal(err)
	}
	pemCert, err := a.Sign(csr, id, host, gateway)
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, pemCert)
}

func TestIssuedCertificateVerifiesAgainstCA(t *testing.T) {
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	roots, err := Roots(a.PEM)
	if err != nil {
		t.Fatal(err)
	}
	c := issue(t, a, "node:n1", "10.1.2.3", false)
	if c.Subject.CommonName != "node:n1" || len(c.IPAddresses) != 1 || c.IPAddresses[0].String() != "10.1.2.3" {
		t.Fatalf("identity not embedded: %v %v", c.Subject, c.IPAddresses)
	}
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth} {
		if _, err = c.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			t.Fatalf("usage %v: %v", usage, err)
		}
	}
	if _, err = c.Verify(x509.VerifyOptions{Roots: roots, DNSName: "10.1.2.3"}); err != nil {
		t.Fatalf("host match: %v", err)
	}
	if _, err = c.Verify(x509.VerifyOptions{Roots: roots, DNSName: "10.9.9.9"}); err == nil {
		t.Fatal("certificate must not verify for another host")
	}
	other, _ := New()
	otherRoots, _ := Roots(other.PEM)
	if _, err = c.Verify(x509.VerifyOptions{Roots: otherRoots}); err == nil {
		t.Fatal("certificate must not verify against a foreign CA")
	}
}

func TestDNSHostGoesIntoDNSNames(t *testing.T) {
	a, _ := New()
	c := issue(t, a, "x", "gw.example", true)
	if len(c.DNSNames) != 1 || c.DNSNames[0] != "gw.example" || len(c.IPAddresses) != 0 {
		t.Fatalf("SANs: %v %v", c.DNSNames, c.IPAddresses)
	}
}

func TestLifetimesAndBackdating(t *testing.T) {
	a, _ := New()
	now := time.Now()
	dev, gw := issue(t, a, "d", "", false), issue(t, a, "g", "", true)
	if !dev.NotBefore.Before(now) {
		t.Fatal("certificate must be backdated to tolerate clock skew")
	}
	if d := dev.NotAfter.Sub(now); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Fatalf("device lifetime %v, want ~90 days", d)
	}
	if d := gw.NotAfter.Sub(now); d < 364*24*time.Hour || d > 366*24*time.Hour {
		t.Fatalf("gateway lifetime %v, want ~1 year", d)
	}
	if !a.Cert.NotBefore.Before(now) || a.Cert.NotAfter.Sub(now) < 9*365*24*time.Hour {
		t.Fatalf("CA validity %v..%v", a.Cert.NotBefore, a.Cert.NotAfter)
	}
}

func TestSignRejectsGarbageAndExpiringCA(t *testing.T) {
	a, _ := New()
	if _, err := a.Sign([]byte("junk"), "x", "", false); err == nil {
		t.Fatal("garbage CSR accepted")
	}
	_, csr, _ := CSR()
	short := *a
	c := *a.Cert
	c.NotAfter = time.Now().Add(30 * time.Minute)
	short.Cert = &c
	if _, err := short.Sign(csr, "x", "", false); err == nil {
		t.Fatal("must refuse to issue when the CA expires within the hour")
	}
	// Leaf validity is capped at the CA's expiry.
	c.NotAfter = time.Now().Add(10 * 24 * time.Hour)
	leaf := issue(t, &short, "x", "", true)
	if leaf.NotAfter.After(c.NotAfter) {
		t.Fatalf("leaf outlives CA: %v > %v", leaf.NotAfter, c.NotAfter)
	}
}

func TestInitCreatesLoadableInstallationAndNeverOverwrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Init(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, "127.0.0.1"); err == nil {
		t.Fatal("existing installation must not be overwritten")
	}
	a, err := Load(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "gateway.crt"), filepath.Join(dir, "gateway.key"))
	if err != nil {
		t.Fatal(err)
	}
	gw, _ := x509.ParseCertificate(pair.Certificate[0])
	roots, _ := Roots(a.PEM)
	if gw.Subject.CommonName != GatewayIdentity {
		t.Fatalf("gateway CN %q", gw.Subject.CommonName)
	}
	if _, err = gw.Verify(x509.VerifyOptions{
		Roots:     roots,
		DNSName:   "127.0.0.1",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		t.Fatal(err)
	}
	if err = Init(filepath.Join(t.TempDir(), "x"), ""); err == nil {
		t.Fatal("empty host accepted")
	}
}

func TestLoadRejectsNonCAAndMissingFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Init(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(dir, "gateway.crt"), filepath.Join(dir, "gateway.key")); err == nil {
		t.Fatal("a leaf certificate must not load as CA")
	}
	if _, err := Load(filepath.Join(dir, "none.crt"), filepath.Join(dir, "none.key")); err == nil {
		t.Fatal("missing files accepted")
	}
	if _, err := Roots([]byte("not pem")); err == nil {
		t.Fatal("invalid roots accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "ca.key")); err != nil {
		t.Fatal(err)
	}
}
