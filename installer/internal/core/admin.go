package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// ErrNodeExists means the Zentrale already knows a server with that ID.
var ErrNodeExists = errors.New("a server with this name exists")

// adminUser names the installer in the core's audit log ("admin:<user>").
const adminUser = "ki-basis-installer"

// Admin talks to a running Zentrale's admin API over TLS, trusting only the
// Zentrale's own certificate authority.
type Admin struct {
	central Central
	key     string
	client  *http.Client
}

// NewAdmin prepares an admin client for c.
func NewAdmin(c Central) (*Admin, error) {
	pem, err := os.ReadFile(c.caFile())
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("pki/ca.crt holds no certificate")
	}
	key, err := c.LoginKey()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy:           nil, // loopback: never via a proxy
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}
	return &Admin{central: c, key: key, client: &http.Client{Transport: transport, Timeout: 30 * time.Second}}, nil
}

// Reachable reports whether the gateway answers with a valid certificate.
// Any HTTP response counts; the request carries no credentials.
func (a *Admin) Reachable(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.central.GatewayURL()+"/v1/models", nil)
	if err != nil {
		return err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Enroll creates a one-time connection file for an outbound agent with the
// given node ID (core: POST /admin/enroll). The file contains a short-lived
// join token; it must be handed to agent-bootstrap and never be logged.
func (a *Admin) Enroll(ctx context.Context, nodeID string) ([]byte, error) {
	body, err := json.Marshal(map[string]string{"id": nodeID, "gateway": a.central.GatewayURL()})
	if err != nil {
		return nil, err
	}
	bundle, err := a.do(ctx, http.MethodPost, "/admin/enroll", body, http.StatusCreated)
	var status *statusError
	if errors.As(err, &status) && status.code == http.StatusConflict {
		return nil, fmt.Errorf("%w: %v", ErrNodeExists, err)
	}
	return bundle, err
}

// NodeConnected reports whether the agent nodeID has reported to the
// Zentrale, which happens with its first heartbeat (core: GET
// /admin/overview, devices[].report).
func (a *Admin) NodeConnected(ctx context.Context, nodeID string) (bool, error) {
	raw, err := a.do(ctx, http.MethodGet, "/admin/overview", nil, http.StatusOK)
	if err != nil {
		return false, err
	}
	var overview struct {
		Devices []struct {
			ID      string `json:"id"`
			Revoked bool   `json:"revoked"`
			Report  struct {
				OS string `json:"os"`
			} `json:"report"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &overview); err != nil {
		return false, fmt.Errorf("admin overview: %w", err)
	}
	for _, d := range overview.Devices {
		if d.ID == nodeID && !d.Revoked && d.Report.OS != "" {
			return true, nil
		}
	}
	return false, nil
}

func (a *Admin) do(ctx context.Context, method, path string, body []byte, want int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.central.GatewayURL()+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.key)
	req.Header.Set("X-User-ID", adminUser)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != want {
		// The error body holds fixed error codes only, never secrets.
		return nil, &statusError{code: resp.StatusCode, message: fmt.Sprintf("%s %s: %s %s", method, path, resp.Status, bytes.TrimSpace(data))}
	}
	return data, nil
}

// statusError is an unexpected HTTP status from the admin API.
type statusError struct {
	code    int
	message string
}

func (e *statusError) Error() string { return e.message }
