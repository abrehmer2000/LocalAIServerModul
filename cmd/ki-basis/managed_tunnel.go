package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

type tunnelProfile struct {
	Target      sshTarget `json:"target"`
	Fingerprint string    `json:"fingerprint"`
	WebPort     int       `json:"web_port"`
	GatewayPort int       `json:"gateway_port"`
}
type managedTunnel struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	State   string `json:"state"`
	Browser string `json:"browser"`
	Gateway string `json:"gateway"`
}

func localTunnelPort(preferred int) (int, error) {
	l, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred))
	if e != nil {
		l, e = net.Listen("tcp", "127.0.0.1:0")
	}
	if e != nil {
		return 0, e
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
func (a *localAgent) tunnelStatus() map[string]string {
	a.tunnel.mu.Lock()
	defer a.tunnel.mu.Unlock()
	return map[string]string{"state": a.tunnel.State, "browser": a.tunnel.Browser, "gateway": a.tunnel.Gateway}
}
func validTunnelPort(p int) bool { return p >= 1 && p <= 65535 }

// verifyTunnelProfile returns the pinned known_hosts line for a profile whose host key still matches.
func verifyTunnelProfile(ctx context.Context, p tunnelProfile) (string, error) {
	fingerprint, line, e := scanHost(ctx, p.Target)
	if e != nil {
		return "", e
	}
	if p.Fingerprint == "" || fingerprint != p.Fingerprint {
		return "", fmt.Errorf("ssh_host_key_changed")
	}
	if !validTunnelPort(p.WebPort) || !validTunnelPort(p.GatewayPort) {
		return "", fmt.Errorf("invalid_tunnel_ports")
	}
	return line, nil
}

func pickTunnelPorts() (web, gateway int, err error) {
	if web, err = localTunnelPort(3000); err != nil {
		return 0, 0, err
	}
	if gateway, err = localTunnelPort(8443); err != nil {
		return 0, 0, err
	}
	if gateway == web {
		gateway, err = localTunnelPort(0)
	}
	return web, gateway, err
}

// tunnelSSHArgs places the forwards before the destination; both remote endpoints
// are fixed to loopback, so the manager opens no public service listeners.
func tunnelSSHArgs(p tunnelProfile, known string, web, gateway int) []string {
	args := sshArgs(p.Target, known)
	dest := args[len(args)-1]
	args = args[:len(args)-1]
	return append(args, "-N", "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", web, p.WebPort),
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", gateway, p.GatewayPort), dest)
}

func (a *localAgent) startTunnel(ctx context.Context, p tunnelProfile) error {
	line, e := verifyTunnelProfile(ctx, p)
	if e != nil {
		return e
	}
	a.tunnel.mu.Lock()
	defer a.tunnel.mu.Unlock()
	if a.tunnel.cancel != nil {
		return fmt.Errorf("tunnel_already_running")
	}
	web, gateway, e := pickTunnelPorts()
	if e != nil {
		return e
	}
	known := filepath.Join(a.dir, "tunnel-known-hosts")
	if e = os.WriteFile(known, []byte(line), 0600); e != nil {
		return e
	}
	work, cancel := context.WithCancel(a.ctx)
	args := tunnelSSHArgs(p, known, web, gateway)
	first := exec.CommandContext(work, "ssh", args...)
	if e = first.Start(); e != nil {
		cancel()
		return fmt.Errorf("ssh_tunnel_failed")
	}
	// OpenSSH signals failure immediately for auth/forwarding errors. A brief
	// startup grace is preferable to claiming an operational connection on Start.
	exited := make(chan struct{})
	go func() { _ = first.Wait(); close(exited) }()
	select {
	case <-exited:
		cancel()
		return fmt.Errorf("ssh_auth_failed_unlock_key")
	case <-time.After(400 * time.Millisecond):
	}
	a.tunnel.cancel = cancel
	a.tunnel.State = "connecting"
	a.tunnel.Browser = "http://127.0.0.1:" + strconv.Itoa(web)
	a.tunnel.Gateway = "https://127.0.0.1:" + strconv.Itoa(gateway)
	go a.watchTunnelReady(work, web)
	go a.superviseTunnel(work, cancel, args, first, exited)
	return nil
}

// watchTunnelReady marks the tunnel connected once the forwarded web port accepts connections.
func (a *localAgent) watchTunnelReady(work context.Context, web int) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-work.Done():
			return
		case <-ticker.C:
			conn, e := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", web), 200*time.Millisecond)
			if e == nil {
				conn.Close()
				a.tunnel.mu.Lock()
				if work.Err() == nil {
					a.tunnel.State = "connected"
				}
				a.tunnel.mu.Unlock()
			}
		}
	}
}

func (a *localAgent) setTunnelState(state string) {
	a.tunnel.mu.Lock()
	a.tunnel.State = state
	a.tunnel.mu.Unlock()
}

// superviseTunnel restarts ssh after unexpected exits until work is cancelled.
func (a *localAgent) superviseTunnel(
	work context.Context, cancel context.CancelFunc, args []string, first *exec.Cmd, exited chan struct{},
) {
	defer func() {
		cancel()
		a.tunnel.mu.Lock()
		a.tunnel.cancel = nil
		a.tunnel.State = "disconnected"
		a.tunnel.mu.Unlock()
	}()
	for {
		select {
		case <-work.Done():
			first.Process.Kill()
			<-exited
			return
		case <-exited:
		}
		if work.Err() != nil {
			return
		}
		a.setTunnelState("reconnecting")
		select {
		case <-work.Done():
			return
		case <-time.After(3 * time.Second):
		}
		first = exec.CommandContext(work, "ssh", args...)
		if e := first.Start(); e != nil {
			return
		}
		exited = make(chan struct{})
		go func(cmd *exec.Cmd, ch chan struct{}) { _ = cmd.Wait(); close(ch) }(first, exited)
		a.setTunnelState("connecting")
	}
}

func readTunnelProfile(dir string) (tunnelProfile, bool) {
	var p tunnelProfile
	raw, e := os.ReadFile(filepath.Join(dir, "central-tunnel.json"))
	return p, e == nil && json.Unmarshal(raw, &p) == nil
}

func (a *localAgent) reconnectTunnel(w http.ResponseWriter, r *http.Request) {
	p, ok := readTunnelProfile(a.dir)
	if !ok {
		writeLocalJSON(w, 409, map[string]string{"error": "tunnel_profile_missing"})
		return
	}
	if e := a.startTunnel(r.Context(), p); e != nil {
		writeLocalJSON(w, 409, map[string]string{"error": e.Error()})
		return
	}
	writeLocalJSON(w, 200, a.tunnelStatus())
}

// resumeTunnel restarts a saved tunnel in the background when the UI starts.
func (a *localAgent) resumeTunnel() {
	profile, ok := readTunnelProfile(a.dir)
	if !ok || !profile.Target.valid() {
		return
	}
	a.setTunnelState("reconnecting")
	go func() {
		if a.startTunnel(a.ctx, profile) != nil {
			a.tunnel.mu.Lock()
			if a.tunnel.cancel == nil {
				a.tunnel.State = "disconnected"
			}
			a.tunnel.mu.Unlock()
		}
	}()
}
func (a *localAgent) connectTunnel(w http.ResponseWriter, r *http.Request) {
	var p tunnelProfile
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !p.Target.valid() {
		writeLocalJSON(w, 400, map[string]string{"error": "invalid_ssh_target"})
		return
	}
	if e := a.startTunnel(r.Context(), p); e != nil {
		writeLocalJSON(w, 409, map[string]string{"error": e.Error()})
		return
	}
	data, _ := json.Marshal(p)
	if writePrivate(filepath.Join(a.dir, "central-tunnel.json"), data) != nil {
		a.tunnel.mu.Lock()
		a.tunnel.cancel()
		a.tunnel.mu.Unlock()
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
		return
	}
	writeLocalJSON(w, 201, a.tunnelStatus())
}
func (a *localAgent) disconnectTunnel(w http.ResponseWriter, r *http.Request) {
	a.tunnel.mu.Lock()
	if a.tunnel.cancel != nil {
		a.tunnel.cancel()
	}
	a.tunnel.mu.Unlock()
	_ = os.Remove(filepath.Join(a.dir, "central-tunnel.json"))
	writeLocalJSON(w, 200, map[string]bool{"disconnected": true})
}
