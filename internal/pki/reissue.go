package pki

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// ReissueGateway replaces the gateway certificate in dir, keeping the CA. The new SANs are the
// old ones plus 127.0.0.1, localhost and hosts, so enrolled agents keep validating.
func ReissueGateway(dir string, hosts []string) error {
	a, err := Load(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
	if err != nil {
		return err
	}
	certPath, keyPath := filepath.Join(dir, "gateway.crt"), filepath.Join(dir, "gateway.key")
	old, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil || len(old.Certificate) == 0 {
		return errors.New("cannot load gateway certificate")
	}
	oldCert, err := x509.ParseCertificate(old.Certificate[0])
	if err != nil {
		return err
	}
	keyPEM, csr, err := CSR()
	if err != nil {
		return err
	}
	certPEM, err := a.SignHosts(csr, GatewayIdentity, unionHosts(oldCert, hosts), true)
	if err != nil {
		return err
	}
	// Keep the cross certificate of a CA migration (see MigrateEd25519) behind the new leaf.
	for _, extra := range old.Certificate[1:] {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: extra})...)
	}
	return replaceFiles(map[string][]byte{certPath: certPEM, keyPath: keyPEM})
}

func unionHosts(old *x509.Certificate, requested []string) []string {
	all := []string{"127.0.0.1", "localhost"}
	all = append(all, old.DNSNames...)
	for _, ip := range old.IPAddresses {
		all = append(all, ip.String())
	}
	all = append(all, requested...)
	slices.Sort(all)
	return slices.Compact(all)
}

// replaceFiles writes every file to a temporary name first so a failure leaves the old set intact.
func replaceFiles(files map[string][]byte) error {
	temps := map[string]string{}
	cleanup := func() {
		for _, t := range temps {
			_ = os.Remove(t)
		}
	}
	for path, data := range files {
		f, err := os.CreateTemp(filepath.Dir(path), ".reissue-*")
		if err != nil {
			cleanup()
			return err
		}
		temps[path] = f.Name()
		_, werr := f.Write(data)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			cleanup()
			return werr
		}
	}
	for path, temp := range temps {
		if err := os.Rename(temp, path); err != nil {
			cleanup()
			return err
		}
		delete(temps, path)
	}
	return nil
}
