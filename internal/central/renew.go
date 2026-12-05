package central

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"os"
	"time"
)

const (
	renewBefore   = 60 * 24 * time.Hour
	renewInterval = 24 * time.Hour
	caWarnWindow  = 365 * 24 * time.Hour
)

// renewCertificateLoop reissues the gateway certificate (same SANs) once less than 60 days remain.
// The gateway certificate lives one year and would otherwise only change on a network change.
func (c *central) renewCertificateLoop(ctx context.Context) {
	c.warnCAEndOfLife()
	c.renewCertificateIfDue(renewBefore)
	t := time.NewTicker(renewInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.renewCertificateIfDue(renewBefore)
		}
	}
}

func (c *central) renewCertificateIfDue(window time.Duration) {
	pair := c.certs.Load()
	if pair == nil || len(pair.Certificate) == 0 {
		return
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || time.Until(leaf.NotAfter) > window {
		return
	}
	c.netMu.Lock()
	defer c.netMu.Unlock()
	// A network change may have reissued the certificate while this call waited for the lock.
	if pair = c.certs.Load(); pair != nil && len(pair.Certificate) > 0 {
		if fresh, err := x509.ParseCertificate(pair.Certificate[0]); err == nil && time.Until(fresh.NotAfter) > window {
			return
		}
	}
	if err := c.reissueCertificate(nil); err != nil {
		slog.Error("Gateway-Zertifikat konnte nicht erneuert werden (gateway certificate renewal failed)", "error", err)
		return
	}
	slog.Info("Gateway-Zertifikat erneuert (gateway certificate renewed)", "previous_expiry", leaf.NotAfter)
}

// warnCAEndOfLife logs when the installation CA has less than a year left; the CA is not renewed automatically.
func (c *central) warnCAEndOfLife() {
	data, err := os.ReadFile(c.cfg.ControlCACert)
	if err != nil {
		return
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return
	}
	if ca, err := x509.ParseCertificate(block.Bytes); err == nil && time.Until(ca.NotAfter) < caWarnWindow {
		slog.Warn("Installations-CA läuft bald ab (installation CA expires soon)", "not_after", ca.NotAfter)
	}
}
