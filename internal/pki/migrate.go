package pki

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// LegacyCAFile is the old Ed25519 CA certificate kept as an additional root after a migration.
const LegacyCAFile = "ca-legacy.crt"

// LegacyPEM returns the retired CA certificate stored next to caPath, or nil if there is none.
func LegacyPEM(caPath string) []byte {
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(caPath), LegacyCAFile))
	return data
}

// MigrateEd25519 replaces an Ed25519 CA in dir with a new ECDSA P-256 CA, without re-enrolling agents.
//
// Why agents keep working: they pin only the old CA. The new CA's public key is cross-signed by the
// old CA, and the cross certificate is appended to gateway.crt, so the server sends
// leaf -> cross certificate -> old root and pinned agents still verify it. Clients that trust only the
// new CA stop at the leaf. Old agent certificates stay valid because ca-legacy.crt is trusted
// for client verification; a renewal then delivers the new ca.crt and the agent pins that.
func MigrateEd25519(dir string) (bool, error) {
	Files.Lock()
	defer Files.Unlock()
	if err := Recover(dir); err != nil {
		return false, err
	}
	caPath, keyPath := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key")
	old, err := Load(caPath, keyPath)
	if err != nil || !old.IsEd25519() {
		return false, err
	}
	oldGateway, err := loadLeaf(filepath.Join(dir, "gateway.crt"))
	if err != nil {
		return false, err
	}
	fresh, err := New()
	if err != nil {
		return false, err
	}
	cross, err := crossSign(fresh, old)
	if err != nil {
		return false, err
	}
	gatewayKey, csr, err := CSR()
	if err != nil {
		return false, err
	}
	leaf, err := fresh.SignHosts(csr, GatewayIdentity, unionHosts(oldGateway, nil), true)
	if err != nil {
		return false, err
	}
	caKey, err := PrivateKeyPEM(fresh.Key)
	if err != nil {
		return false, err
	}
	// One journaled swap: a crash is completed by Recover, so CA, gateway and legacy CA never disagree.
	err = replaceFiles(map[string][]byte{
		filepath.Join(dir, LegacyCAFile):  old.PEM,
		filepath.Join(dir, "gateway.crt"): append(leaf, cross...), filepath.Join(dir, "gateway.key"): gatewayKey,
		caPath: fresh.PEM, keyPath: caKey,
	})
	if err != nil {
		return false, err
	}
	slog.Warn("Installations-CA von Ed25519 auf ECDSA P-256 umgestellt; die alte CA bleibt für angemeldete Agenten vertrauenswürdig "+
		"(CA migrated from Ed25519 to ECDSA P-256; the old CA stays trusted for enrolled agents until they renew)", "dir", dir)
	return true, nil
}

// crossSign certifies the new CA's key and name with the old CA.
func crossSign(fresh, old *Authority) ([]byte, error) {
	t := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               fresh.Cert.Subject,
		SubjectKeyId:          fresh.Cert.SubjectKeyId,
		NotBefore:             fresh.Cert.NotBefore,
		NotAfter:              fresh.Cert.NotAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	if t.NotAfter.After(old.Cert.NotAfter) {
		t.NotAfter = old.Cert.NotAfter
	}
	if !t.NotAfter.After(time.Now().Add(time.Hour)) {
		return nil, errors.New("CA expires too soon")
	}
	der, err := x509.CreateCertificate(rand.Reader, t, old.Cert, fresh.Cert.PublicKey, old.Key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

func loadLeaf(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("cannot load gateway certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}
