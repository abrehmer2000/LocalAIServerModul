package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"localaiserver/internal/control"
)

type remoteInstallRequest struct {
	Target      sshTarget      `json:"target"`
	Fingerprint string         `json:"fingerprint"`
	Bundle      control.Bundle `json:"bundle"`
	Runtime     string         `json:"runtime_archive"`
	Service     bool           `json:"service"`
	Resume      bool           `json:"resume"`
}

type remoteOutcome struct {
	Connected      bool   `json:"connected"`
	NodeID         string `json:"node_id"`
	Service        bool   `json:"service"`
	AlreadyRunning bool   `json:"already_running"`
}

func (a *localAgent) remoteInstall(w http.ResponseWriter, r *http.Request) {
	if !a.remoteMu.TryLock() {
		writeLocalJSON(w, 409, map[string]string{"error": "ssh_install_in_progress"})
		return
	}
	defer a.remoteMu.Unlock()
	in, err := decodeRemoteInstall(w, r)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	outcome, err := a.installRemote(r.Context(), in)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeLocalJSON(w, 201, map[string]any{
		"connected": true, "node_id": in.Bundle.NodeID, "service": outcome.Service, "message": installMessage(outcome),
	})
}

func decodeRemoteInstall(w http.ResponseWriter, r *http.Request) (remoteInstallRequest, *apiError) {
	var in remoteInstallRequest
	if !decodeBody(w, r, 64<<10, &in) || !in.Target.valid() {
		return in, newAPIError(400, "invalid_ssh_target")
	}
	expiry, e := time.Parse(time.RFC3339, in.Bundle.Expires)
	if in.Bundle.Version != 1 || (!in.Resume && (e != nil || time.Now().After(expiry))) {
		return in, newAPIError(400, "connection_file_expired")
	}
	return in, nil
}

func validRuntimeArchiveName(path string) bool {
	lower := strings.ToLower(path)
	return filepath.IsAbs(path) &&
		(strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"))
}

// installRemote runs all local preparation before the first command that changes the target.
func (a *localAgent) installRemote(ctx context.Context, in remoteInstallRequest) (remoteOutcome, *apiError) {
	fingerprint, line, e := scanHost(ctx, in.Target)
	if e != nil || fingerprint != in.Fingerprint || in.Fingerprint == "" {
		return remoteOutcome{}, newAPIError(409, "ssh_host_key_changed")
	}
	if !in.Resume && in.Runtime != "" && !validRuntimeArchiveName(in.Runtime) {
		return remoteOutcome{}, newAPIError(400, "runtime_archive_not_found")
	}
	// All key material remains on the manager. Only the public host key, agent,
	// optional runtime archive and one-time enrollment bundle reach the target.
	tmp, e := os.MkdirTemp(a.dir, ".ssh-install-")
	if e != nil {
		return remoteOutcome{}, newAPIError(500, "storage_failed")
	}
	defer os.RemoveAll(tmp)
	known := filepath.Join(tmp, "known_hosts")
	if os.WriteFile(known, []byte(line), 0600) != nil {
		return remoteOutcome{}, newAPIError(500, "storage_failed")
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	arch, apiErr := remoteArch(ctx, in.Target, known)
	if apiErr != nil {
		return remoteOutcome{}, apiErr
	}
	archive, apiErr := buildTransferArchive(tmp, in, arch)
	if apiErr != nil {
		return remoteOutcome{}, apiErr
	}
	defer archive.Close()
	return runRemoteBootstrap(ctx, in, known, archive)
}

func remoteArch(ctx context.Context, t sshTarget, known string) (string, *apiError) {
	out, e := sshRun(ctx, t, known, "uname -s; uname -m", nil)
	if e != nil {
		return "", newAPIError(502, "ssh_auth_failed_unlock_key")
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 || fields[len(fields)-2] != "Linux" {
		return "", newAPIError(409, "ssh_linux_required")
	}
	arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[fields[len(fields)-1]]
	if arch == "" {
		return "", newAPIError(409, "ssh_architecture_unsupported")
	}
	return arch, nil
}

// buildTransferArchive prepares the small upload before any target changes, so a
// missing local runtime file cannot leave a half-installed target.
func buildTransferArchive(tmp string, in remoteInstallRequest, arch string) (*os.File, *apiError) {
	payload := ""
	if !in.Resume {
		var e error
		if payload, e = remotePayload("linux", arch); e != nil {
			return nil, newAPIError(409, "ssh_agent_package_missing")
		}
	}
	upload, e := os.CreateTemp(tmp, "payload-")
	if e != nil {
		return nil, newAPIError(500, "storage_failed")
	}
	e = writeTransferTar(upload, in, payload)
	upload.Close()
	if e != nil {
		return nil, newAPIError(400, "runtime_archive_not_found")
	}
	f, e := os.Open(upload.Name())
	if e != nil {
		return nil, newAPIError(500, "storage_failed")
	}
	return f, nil
}

func tarAddFile(tw *tar.Writer, path, name string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > 1<<30 {
		return errors.New("invalid_payload")
	}
	if e = tw.WriteHeader(&tar.Header{Name: name, Size: info.Size(), Mode: 0700}); e != nil {
		return e
	}
	_, e = io.Copy(tw, f)
	return e
}

func writeTransferTar(out io.Writer, in remoteInstallRequest, payload string) error {
	tw := tar.NewWriter(out)
	if !in.Resume {
		if e := tarAddFile(tw, payload, "ki-basis"); e != nil {
			return e
		}
		if in.Runtime != "" {
			if e := tarAddFile(tw, in.Runtime, "runtime-package"); e != nil {
				return e
			}
		}
	}
	bundle, _ := json.Marshal(in.Bundle)
	if e := tw.WriteHeader(&tar.Header{Name: "connection.json", Size: int64(len(bundle)), Mode: 0600}); e != nil {
		return e
	}
	if _, e := tw.Write(bundle); e != nil {
		return e
	}
	return tw.Close()
}

// remoteBootstrapCommand uses a fixed destination and fixed commands, with no
// interpolation of user-controlled shell text. An existing identity is never overwritten.
func remoteBootstrapCommand(in remoteInstallRequest) string {
	command := `umask 077; d="$HOME/.local/share/KI-Basis"; mkdir -p "$d" || exit 1; s=$(mktemp -d "$d/.transfer-XXXXXX") || exit 1; ` +
		`trap 'rm -rf "$s"' EXIT; tar -xf - -C "$s" || exit 1; `
	if in.Resume {
		command += `test -f "$d/ki-basis" || exit 1; "$d/ki-basis" agent-bootstrap --resume --dir "$d/agent" --bundle "$s/connection.json"`
	} else {
		command += `if test -e "$d/agent/agent.json"; then ` +
			`printf '%s\n' 'KI_BASIS_SETUP:{"error":"agent_identity_already_exists"}'; exit 1; fi; ` +
			`"$s/ki-basis" agent-bootstrap --install-executable "$d/ki-basis" --dir "$d/agent" ` +
			`--bundle "$s/connection.json" --runtime "$s/runtime-package"`
	}
	if in.Service {
		command += " --service"
	}
	return command
}

func runRemoteBootstrap(ctx context.Context, in remoteInstallRequest, known string, archive io.Reader) (remoteOutcome, *apiError) {
	var outcome remoteOutcome
	result, e := sshRun(ctx, in.Target, known, remoteBootstrapCommand(in), archive)
	if e != nil {
		if diagnostic, ok := parseBootstrapFailure(result); ok {
			return outcome, &apiError{Status: 409, Code: diagnostic.Code, Body: diagnostic}
		}
		return outcome, newAPIError(502, "ssh_install_failed_check_target")
	}
	if json.Unmarshal(result, &outcome) != nil || !outcome.Connected || outcome.NodeID != in.Bundle.NodeID {
		return outcome, newAPIError(502, "ssh_install_result_invalid")
	}
	return outcome, nil
}

func installMessage(outcome remoteOutcome) string {
	switch {
	case outcome.AlreadyRunning:
		return "Die passende Agent-Identität ist bereits aktiv. Es wurde kein zweiter Prozess gestartet und keine Anmeldung ersetzt. " +
			"Den Neustartmodus im ursprünglichen Installationsabschluss prüfen."
	case outcome.Service:
		return "Agent installiert und angemeldet. Systemdienst für automatischen Start eingerichtet. Weiter im zentralen Dashboard."
	}
	return "Agent installiert und angemeldet. Weiter im zentralen Dashboard. " +
		"Start im Hintergrund; automatischer Start nach Neustart ist nicht eingerichtet."
}
