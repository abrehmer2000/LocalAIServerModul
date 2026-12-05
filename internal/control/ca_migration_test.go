package control_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"localaiserver/internal/agent"
	"localaiserver/internal/config"
	"localaiserver/internal/control"
	"localaiserver/internal/pki"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ed25519Install writes the pki directory of a release that still used an Ed25519 CA.
func ed25519Install(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "KI-Basis installation CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return err
	}
	keyPEM, _ := pki.PrivateKeyPEM(priv)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	gwKey, csr, _ := pki.CSR()
	for name, data := range map[string][]byte{"ca.crt": caPEM, "ca.key": keyPEM} {
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			return err
		}
	}
	ca, err := pki.Load(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
	if err != nil {
		return err
	}
	cert, err := ca.Sign(csr, pki.GatewayIdentity, "127.0.0.1", true)
	if err != nil {
		return err
	}
	for name, data := range map[string][]byte{"gateway.crt": cert, "gateway.key": gwKey} {
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func TestEd25519CAMigrationKeepsEnrolledAgentsWorking(t *testing.T) {
	f := setupPKI(t, ed25519Install)
	pkiDir := filepath.Dir(f.c.ControlCACert)
	oldCA, _ := os.ReadFile(f.c.ControlCACert)
	n := config.Node{ID: "mig", URL: "https://127.0.0.1:9997", Model: "chat", UpstreamModel: "local", Revision: "r1", Capacity: 1}
	token := "jt_" + string(bytes.Repeat([]byte("e"), 64))
	f.grant(n, token, time.Now().Add(time.Minute))
	path := filepath.Join(f.dir, "mig.json")
	if err := agent.Join(context.Background(), f.server.URL, token, f.c.ControlCACert, path); err != nil {
		t.Fatal(err)
	}
	// Age the agent certificate so that its next heartbeat renews it; it is still signed by the old CA.
	state, _ := agent.Load(path)
	block, _ := pem.Decode([]byte(state.Identity.Certificate))
	cert, _ := x509.ParseCertificate(block.Bytes)
	oldFingerprint := control.Fingerprint(cert.Raw)
	ca, _ := pki.Load(f.c.ControlCACert, f.c.ControlCAKey)
	cert.NotAfter = time.Now().Add(20 * 24 * time.Hour)
	der, err := x509.CreateCertificate(rand.Reader, cert, ca.Cert, cert.PublicKey, ca.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.store.Renew(context.Background(), n.ID, oldFingerprint, control.Fingerprint(der)); err != nil {
		t.Fatal(err)
	}
	state.Identity.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))

	// Restart the Zentrale with the migration, as assemble does at startup.
	f.server.Close()
	f.g.Close()
	f.control.Close()
	if migrated, err := pki.MigrateEd25519(pkiDir); err != nil || !migrated {
		t.Fatalf("migrate: %v %v", migrated, err)
	}
	if again, err := pki.MigrateEd25519(pkiDir); err != nil || again {
		t.Fatalf("second migration must be a no-op: %v %v", again, err)
	}
	f.start()
	newCA, _ := os.ReadFile(f.c.ControlCACert)
	if bytes.Equal(newCA, oldCA) {
		t.Fatal("CA not replaced")
	}
	if legacy, _ := os.ReadFile(filepath.Join(pkiDir, pki.LegacyCAFile)); !bytes.Equal(legacy, oldCA) {
		t.Fatal("old CA not kept as ca-legacy.crt")
	}

	// A client that knows only the new CA reaches the gateway.
	newRoots, _ := pki.Roots(newCA)
	conn, err := tls.Dial("tcp", f.server.Listener.Addr().String(), &tls.Config{RootCAs: newRoots, ServerName: "127.0.0.1"})
	if err != nil {
		t.Fatalf("new-CA client: %v", err)
	}
	conn.Close()

	// The enrolled agent still pins only the old CA and keeps working, then renews into the new CA.
	state.Gateway = f.server.URL
	data, _ := json.Marshal(state)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	runner, err := agent.New(path, "http://127.0.0.1:8081")
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	if err = runner.Heartbeat(context.Background(), false); err != nil {
		t.Fatalf("old agent after migration: %v", err)
	}
	renewed, err := agent.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Identity.CA != string(newCA) {
		t.Fatal("renewal did not deliver the new ca.crt")
	}
	block, _ = pem.Decode([]byte(renewed.Identity.Certificate))
	leaf, _ := x509.ParseCertificate(block.Bytes)
	if _, err = leaf.Verify(x509.VerifyOptions{Roots: newRoots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("renewed certificate not issued by the new CA: %v", err)
	}
	if err = runner.Heartbeat(context.Background(), false); err != nil {
		t.Fatalf("renewed agent: %v", err)
	}
}
