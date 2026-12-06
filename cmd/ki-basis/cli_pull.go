package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"localaiserver/internal/catalog"
	"localaiserver/internal/management"
	"net/url"
	"slices"
	"strings"
	"time"
)

// defaultStallLimit is how long pull waits while the line it shows does not change.
const defaultStallLimit = 30 * time.Minute

// hubCandidate is the answer of /admin/hub/resolve and /admin/hub/approve.
type hubCandidate struct {
	Profile struct {
		License string `json:"license"`
	} `json:"profile"`
	Model struct {
		ID         string `json:"id"`
		Repository string `json:"repository"`
		Filename   string `json:"filename"`
		Commit     string `json:"commit"`
		SHA256     string `json:"sha256"`
		Size       int64  `json:"size"`
	} `json:"model"`
}

// pull makes a model ready like "ollama pull": a Hugging Face model is first shown and approved (exact commit and
// SHA-256); then the model is deployed on a server and pull waits until it is downloaded and ready for "ki-basis run".
func (a *cliApp) pull(ctx context.Context, ref string, opts cliOpts) error {
	if !strings.Contains(ref, "/") { // a catalog name is already pinned and approved by the release
		return a.deploy(ctx, ref, "", opts)
	}
	request := map[string]any{"ref": ref, "file": opts.file}
	var c hubCandidate
	if err := a.conn.callJSON(ctx, "POST", "/admin/hub/resolve", request, &c); err != nil {
		var api *cliError
		if errors.As(err, &api) && len(api.files) > 0 {
			fmt.Fprintln(a.errOut, "Passende Dateien:\n  "+strings.Join(api.files, "\n  "))
		}
		return err
	}
	m := c.Model
	fmt.Fprintf(a.out, "Repository:  %s\nDatei:       %s\nGröße:       %s\nCommit:      %s\nSHA-256:     %s\n"+
		"Lizenz:      %s\nModellname:  %s\n", m.Repository, m.Filename, humanSize(m.Size), m.Commit, m.SHA256, c.Profile.License, m.ID)
	fmt.Fprintln(a.out, "Hinweis: ungeprüft, nicht von KI-Basis getestet, ohne Bilder. Nur freigeben, wenn Sie der Quelle vertrauen.")
	if !opts.yes && !a.confirm(ctx, "Freigeben? [j/N] ") {
		return errors.New("abgebrochen, nichts freigegeben")
	}
	if c.Profile.License == catalog.LicenseUnknown && !opts.licenseOK {
		// --yes alone never confirms an unknown licence: the Zentrale refuses it with hub_license_unconfirmed.
		if opts.yes || !a.confirm(ctx, "Lizenz unbekannt – trotzdem freigeben? [j/N] ") {
			return &cliError{code: "hub_license_unconfirmed"}
		}
		opts.licenseOK = true
	}
	request["commit"], request["approve_sha256"] = m.Commit, m.SHA256
	request["accept_unknown_license"] = opts.licenseOK
	if err := a.conn.callJSON(ctx, "POST", "/admin/hub/approve", request, nil); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Freigegeben: %s\n", m.ID)
	if opts.approveOnly {
		fmt.Fprintf(a.out, "Bereitstellen später mit „ki-basis pull %s“ oder im Dashboard unter „Modell hinzufügen“.\n", m.ID)
		return nil
	}
	return a.deploy(ctx, m.ID, m.SHA256, opts)
}

// deployStatus is one server of GET /admin/models/{alias}/status.
type deployStatus struct {
	Device     string `json:"device"`
	NodeID     string `json:"node_id"`
	State      string `json:"state"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Error      string `json:"error"`
}

// deploy asks the Zentrale to put alias on one server and follows its status until the model can answer.
// Ctrl+C only ends the waiting here; the server keeps downloading.
func (a *cliApp) deploy(ctx context.Context, alias, sha string, opts cliOpts) error {
	var started struct {
		Device     string `json:"device"`
		NodeID     string `json:"node_id"`
		StatusPath string `json:"status_path"`
	}
	request := map[string]any{"device": opts.device, "approve_sha256": sha}
	path := "/admin/models/" + url.PathEscape(alias)
	if err := a.conn.callJSON(ctx, "POST", path+"/deploy", request, &started); err != nil {
		var api *cliError
		if errors.As(err, &api) && len(api.devices) > 0 {
			fmt.Fprintln(a.errOut, "Server:\n  "+strings.Join(api.devices, "\n  "))
		}
		return err
	}
	fmt.Fprintf(a.out, "Wird bereitgestellt: %s (Strg+C beendet nur die Anzeige, der Server lädt weiter)\n", alias)
	last, lastChange := "", a.now()
	for {
		var status struct {
			Servers []deployStatus `json:"servers"`
		}
		if err := a.conn.callJSON(ctx, "GET", path+"/status", nil, &status); err != nil {
			return err
		}
		if s, ok := deployEntry(status.Servers, started.NodeID, started.Device); ok {
			switch s.State {
			case management.StateRunning, management.StateStandby:
				fmt.Fprintf(a.out, "Bereit. Loslegen mit: ki-basis run %s\n", alias)
				return nil
			case management.StateError:
				return fmt.Errorf("Bereitstellung fehlgeschlagen (%s). Details im Dashboard.", s.Error) //nolint:staticcheck // German text
			}
			if line := progressLine(s); line != last {
				fmt.Fprintln(a.out, line)
				last, lastChange = line, a.now()
			}
		}
		if a.now().Sub(lastChange) > cmp.Or(a.stallLimit, defaultStallLimit) {
			return errors.New("Bereitstellung kommt nicht voran. Zustand im Dashboard prüfen.") //nolint:staticcheck // German text
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(a.pollEvery):
		}
	}
}

// deployEntry finds the server of a deploy: by its node id, else by its machine, because a slot that was issued again
// (a failed enrollment is repeated by deploy) has a new node id.
func deployEntry(servers []deployStatus, nodeID, device string) (deployStatus, bool) {
	if i := slices.IndexFunc(servers, func(s deployStatus) bool { return s.NodeID == nodeID }); i >= 0 {
		return servers[i], true
	}
	if i := slices.IndexFunc(servers, func(s deployStatus) bool { return device != "" && s.Device == device }); i >= 0 {
		return servers[i], true
	}
	return deployStatus{}, false
}

// progressLine says in words what the server does; a download shows the percentage in steps of 5 so a pipe stays short.
func progressLine(s deployStatus) string {
	switch s.State {
	case management.StateDownloading:
		if s.Total > 0 {
			return fmt.Sprintf("Lädt herunter: %d %% von %s", s.Downloaded*100/s.Total/5*5, humanSize(s.Total))
		}
		return "Lädt herunter …"
	case management.StateVerifying:
		return "Prüft die Prüfsumme …"
	case management.StateCopying:
		return "Kopiert die Modelldatei …"
	case management.StateRuntimeDownloading:
		return "Lädt die Laufzeit (llama.cpp) …"
	case management.StateStarting, management.StateDownloaded:
		return "Startet das Modell …"
	}
	return "Wartet auf den Server …"
}

// confirm asks a yes/no question; anything but j, ja, y or yes (and a closed stdin) means no. Ctrl+C answers no at once:
// the input is read on the side because a terminal read cannot be interrupted.
func (a *cliApp) confirm(ctx context.Context, question string) bool {
	fmt.Fprint(a.out, question)
	if a.inBuf == nil {
		a.inBuf = bufio.NewReader(a.in)
	}
	answer := make(chan string, 1)
	go func() {
		line, _ := a.inBuf.ReadString('\n')
		answer <- line
	}()
	var line string
	select {
	case line = <-answer:
	case <-a.sigs:
		fmt.Fprintln(a.out, "\nabgebrochen")
	case <-ctx.Done(): // cliCommand took the signal and cancelled ctx
		fmt.Fprintln(a.out, "\nabgebrochen")
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "j", "ja", "y", "yes":
		return true
	}
	return false
}
