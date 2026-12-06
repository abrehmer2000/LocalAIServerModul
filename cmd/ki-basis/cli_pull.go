package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"localaiserver/internal/catalog"
	"strings"
)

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

// pull approves a Hugging Face model for the library: it shows what the Zentrale resolved and, after confirmation,
// approves exactly that commit and SHA-256. The download itself happens when the model is assigned in the dashboard.
func (a *cliApp) pull(ctx context.Context, ref string, opts cliOpts) error {
	if !strings.Contains(ref, "/") {
		return fmt.Errorf("„%s“ ist ein Katalogmodell. Katalogmodelle werden im Dashboard einem Server zugewiesen "+
			"(„Server hinzufügen“ oder „Modell hinzufügen“). Mit „ki-basis pull hf.co/<konto>/<repo>[:quant]“ geben Sie ein "+
			"Modell von Hugging Face frei", ref)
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
	if !opts.yes && !a.confirm("Freigeben? [j/N] ") {
		return errors.New("abgebrochen, nichts freigegeben")
	}
	if c.Profile.License == catalog.LicenseUnknown && !opts.licenseOK {
		// --yes alone never confirms an unknown licence: the Zentrale refuses it with hub_license_unconfirmed.
		if opts.yes || !a.confirm("Lizenz unbekannt – trotzdem freigeben? [j/N] ") {
			return &cliError{code: "hub_license_unconfirmed"}
		}
		opts.licenseOK = true
	}
	request["commit"], request["approve_sha256"] = m.Commit, m.SHA256
	request["accept_unknown_license"] = opts.licenseOK
	if err := a.conn.callJSON(ctx, "POST", "/admin/hub/approve", request, nil); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Freigegeben: %s\nDas Modell lässt sich jetzt im Dashboard unter „Modell hinzufügen“ einem Server zuweisen "+
		"(Download mit Prüfsumme).\n", m.ID)
	return nil
}

// confirm asks a yes/no question; anything but j, ja, y or yes (and a closed stdin) means no.
func (a *cliApp) confirm(question string) bool {
	fmt.Fprint(a.out, question)
	if a.inBuf == nil {
		a.inBuf = bufio.NewReader(a.in)
	}
	line, _ := a.inBuf.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "j", "ja", "y", "yes":
		return true
	}
	return false
}
