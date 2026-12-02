package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type sshTarget struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user"`
	Key  string `json:"key"`
}

func (t sshTarget) valid() bool {
	hostOK := len(t.Host) <= 253 && (net.ParseIP(t.Host) != nil || regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*$`).MatchString(t.Host))
	userOK := regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`).MatchString(t.User)
	return hostOK && t.Port > 0 && t.Port <= 65535 && userOK && (t.Key == "" || filepath.IsAbs(t.Key))
}
func scanHost(ctx context.Context, t sshTarget) (string, string, error) {
	if !t.valid() {
		return "", "", errors.New("invalid_ssh_target")
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, e := exec.CommandContext(c, "ssh-keyscan", "-T", "5", "-p", strconv.Itoa(t.Port), "-t", "ed25519,ecdsa,rsa", t.Host).Output()
	if e != nil {
		return "", "", errors.New("ssh_host_unreachable")
	}
	// Pick a stable algorithm order across scans, independent of connection timing.
	keys := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 {
			keys[fields[1]] = line
		}
	}
	for _, algorithm := range []string{"ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa"} {
		line, ok := keys[algorithm]
		if !ok {
			continue
		}
		fields := strings.Fields(line)
		raw, e := base64.StdEncoding.DecodeString(fields[2])
		if e != nil {
			continue
		}
		hash := sha256.Sum256(raw)
		return "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:]), line + "\n", nil
	}
	return "", "", errors.New("ssh_host_key_unavailable")
}
func sshArgs(t sshTarget, known string) []string {
	args := []string{
		"-F", os.DevNull, "-T", "-p", strconv.Itoa(t.Port),
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile=" + known,
		"-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=30", "-o", "ServerAliveCountMax=3",
	}
	if t.Key != "" {
		args = append(args, "-i", t.Key, "-o", "IdentitiesOnly=yes")
	}
	return append(args, t.User+"@"+t.Host)
}
func sshRun(ctx context.Context, t sshTarget, known, command string, input io.Reader) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(t, known), command)...)
	cmd.Stdin = input
	// Do not return raw SSH output: it can contain local paths or remote startup messages.
	var out boundedSSHOutput
	cmd.Stdout = &out
	if e := cmd.Run(); e != nil {
		return out.Bytes(), errors.New("ssh_auth_or_command_failed")
	}
	return out.Bytes(), nil
}
func remotePayload(osName, arch string) (string, error) {
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	if osName == runtime.GOOS && arch == runtime.GOARCH {
		return exe, nil
	}
	path := filepath.Join(filepath.Dir(exe), "agents", osName+"-"+arch, "ki-basis")
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() {
		return "", errors.New("ssh_agent_package_missing")
	}
	return path, nil
}
func (a *localAgent) remoteCheck(w http.ResponseWriter, r *http.Request) {
	var t sshTarget
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&t) != nil || decoder.Decode(new(any)) != io.EOF || !t.valid() {
		writeLocalJSON(w, 400, map[string]string{"error": "invalid_ssh_target"})
		return
	}
	fingerprint, _, e := scanHost(r.Context(), t)
	if e != nil {
		writeLocalJSON(w, 502, map[string]string{"error": e.Error()})
		return
	}
	writeLocalJSON(w, 200, map[string]string{
		"fingerprint": fingerprint,
		"message":     "Host-Schlüssel mit der Serverkonsole oder Administration vergleichen. Erst danach bestätigen.",
	})
}

// agent-bootstrap is the noninteractive half of SSH provisioning. The imported
// runtime is probed before consuming an enrollment grant. Identity reuse is refused.
func agentBootstrapCommand(args []string) error {
	// Implemented separately so the same provider-neutral provisioning works with
	// cloud-init and administrative deployment tools as well as the browser manager.
	err := bootstrapAgent(args)
	if err != nil {
		failure := bootstrapFailure{Code: "agent_setup_failed"}
		var detail *bootstrapFailure
		if errors.As(err, &detail) {
			failure = *detail
		} else if bootstrapErrorAllowed(err.Error()) {
			failure.Code = err.Error()
		}
		raw, _ := json.Marshal(failure)
		fmt.Fprintln(os.Stdout, "KI_BASIS_SETUP:"+string(raw))
	}
	return err
}

func bootstrapErrorAllowed(code string) bool {
	switch code {
	case "agent_storage_unavailable", "agent_identity_missing", "agent_setup_in_progress",
		"agent_identity_already_exists", "agent_identity_mismatch", "agent_identity_unreadable",
		"agent_settings_invalid", "agent_enrollment_failed", "agent_service_unavailable_or_failed",
		"agent_service_start_failed", "agent_background_start_failed", "runtime_incompatible",
		"runtime_archive_invalid", "setup_checks_failed":
		return true
	}
	return false
}
func parseBootstrapFailure(raw []byte) (bootstrapFailure, bool) {
	if len(raw) > 64<<10 {
		return bootstrapFailure{}, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "KI_BASIS_SETUP:") {
			continue
		}
		var failure bootstrapFailure
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "KI_BASIS_SETUP:")), &failure) != nil || !bootstrapErrorAllowed(failure.Code) {
			continue
		}
		// Only fixed diagnostic IDs/states reach the UI; remote messages are discarded.
		clean := []setupCheck{}
		for _, check := range failure.Checks {
			if check.State == "error" {
				if message, ok := remoteCheckMessages[check.ID]; ok {
					clean = append(clean, setupCheck{check.ID, "error", message})
				}
			}
		}
		failure.Checks = clean
		return failure, true
	}
	return bootstrapFailure{}, false
}

var remoteCheckMessages = map[string]string{
	"runtime":  "Laufzeit fehlt oder startet nicht. Ein passendes Linux-llama.cpp-Paket auswählen und erneut installieren.",
	"port":     "Kein freier Modellserver-Port verfügbar. Vorhandenen Modellprozess prüfen.",
	"storage":  "Speicherpfad nicht zugänglich. Schreibbaren dauerhaften Speicher bereitstellen.",
	"space":    "Für das Standardmodell ist zu wenig Speicher frei (etwa 14,7 GB erforderlich).",
	"writable": "Speicher ist nicht beschreibbar. Rechte des SSH-Benutzers prüfen.",
	"model":    "Die gespeicherte Modelldatei fehlt. Im lokalen Agent-Assistenten den Pfad korrigieren.",
	"connection": "Zentrale vom Zielserver nicht sicher erreichbar. HTTPS-Adresse und Zertifikat prüfen; " +
		"bei 127.0.0.1 muss der Tunnel auf diesem Zielserver bestehen. Der Manager-Tunnel genügt nicht.",
}

// Preserve bounded protocol output while continuing to drain the SSH process.
type boundedSSHOutput struct{ bytes.Buffer }

func (b *boundedSSHOutput) Write(data []byte) (int, error) {
	count := len(data)
	if remaining := (64 << 10) - b.Len(); remaining > 0 {
		if len(data) > remaining {
			data = data[:remaining]
		}
		b.Buffer.Write(data)
	}
	return count, nil
}
