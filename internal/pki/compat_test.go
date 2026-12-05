package pki

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewCertificatesUseECDSAP256(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Init(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	ca, err := Load(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	if ca.IsEd25519() || ca.Cert.PublicKeyAlgorithm != x509.ECDSA {
		t.Fatal("CA must be ECDSA")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "gateway.crt"))
	gw := parse(t, data)
	pub, ok := gw.PublicKey.(*ecdsa.PublicKey)
	if gw.PublicKeyAlgorithm != x509.ECDSA || !ok || pub.Curve != elliptic.P256() {
		t.Fatal("gateway key must be ECDSA P-256")
	}
	if gw.SignatureAlgorithm != x509.ECDSAWithSHA256 {
		t.Fatalf("gateway signature = %v", gw.SignatureAlgorithm)
	}
}

func TestLegacyEd25519CAStillLoadsAndSigns(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	tpl := &x509.Certificate{
		SerialNumber: serial(), IsCA: true, BasicConstraintsValid: true, Subject: pkix.Name{CommonName: "legacy"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0), KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, _ := PrivateKeyPEM(key)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600)
	_ = os.WriteFile(filepath.Join(dir, "ca.key"), keyPEM, 0600)
	ca, err := Load(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
	if err != nil || !ca.IsEd25519() {
		t.Fatalf("legacy CA load: %v", err)
	}
	// An old agent sends an Ed25519 CSR; a new one sends ECDSA.
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)
	edCSR, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, edKey)
	if _, err = ca.Sign(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: edCSR}), "n1", "", false); err != nil {
		t.Fatalf("Ed25519 CSR: %v", err)
	}
	_, csr, _ := CSR()
	if _, err = ca.Sign(csr, "n2", "", false); err != nil {
		t.Fatalf("ECDSA CSR: %v", err)
	}
}

func TestSignRejectsOtherCurves(t *testing.T) {
	ca, _ := New()
	k, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, k)
	if _, err := ca.Sign(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), "n", "", false); err == nil {
		t.Fatal("P-384 must be rejected")
	}
}
