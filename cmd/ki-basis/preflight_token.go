package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"

	"localaiserver/internal/control"
	"localaiserver/internal/management"
)

// checkJoinToken asks the central whether the connection file is still unused; the token is not consumed.
func (o *setupInspection) checkJoinToken(ctx context.Context, bundle *control.Bundle, roots *x509.CertPool) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, _ := json.Marshal(management.JoinRequest{Token: bundle.Token})
	req, _ := http.NewRequestWithContext(c, "POST", bundle.Gateway+"/internal/join/check", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	tr := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}
	defer tr.CloseIdleConnections()
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		o.add("connection", "error",
			"Die Verbindungsdatei wurde bereits verwendet oder ist abgelaufen. Erstellen Sie im Dashboard eine neue Datei.")
	}
}

// hasGGUFMagic reports whether the file starts with the GGUF magic bytes.
func hasGGUFMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 4)
	_, err = io.ReadFull(f, head)
	return err == nil && string(head) == "GGUF"
}
