package control

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/event"
)

// loadHub restores the approved open-library entries into the catalog; an unreadable entry is skipped, not trusted.
func (s *Service) loadHub(ctx context.Context) error {
	rows, err := s.store.HubModels(ctx)
	if err != nil {
		return err
	}
	var profiles []catalog.Profile
	for _, raw := range rows {
		var p catalog.Profile
		if json.Unmarshal([]byte(raw), &p) != nil {
			slog.Warn("Modellbibliothek: Eintrag unlesbar, übersprungen")
			continue
		}
		profiles = append(profiles, p)
	}
	catalog.SetHub(profiles)
	return nil
}

type hubRequest struct {
	Ref  string `json:"ref"`  // hf.co/<owner>/<repo>:<quant> or <owner>/<repo>
	File string `json:"file"` // optional exact .gguf name
	// Approve confirms the SHA-256 shown by the resolve step; Commit pins the revision that was shown.
	Commit  string `json:"commit"`
	Approve string `json:"approve_sha256"`
}

// hubResolve looks up a library reference at Hugging Face and shows what would be installed; it changes nothing.
func (s *Service) hubResolve(w http.ResponseWriter, r *http.Request) {
	var in hubRequest
	if decode(w, r, &in) != nil {
		deny(w, 400)
		return
	}
	c, ok := s.resolveHub(r.Context(), w, in, "")
	if ok {
		respond(w, 200, c)
	}
}

// hubApprove adds the library model to the catalog, but only if the operator confirms exactly the SHA-256 of the
// file at the shown commit. The reference is resolved again, so nothing the browser sends is trusted.
func (s *Service) hubApprove(w http.ResponseWriter, r *http.Request) {
	var in hubRequest
	if decode(w, r, &in) != nil || in.Commit == "" {
		deny(w, 400)
		return
	}
	ctx := r.Context()
	c, ok := s.resolveHub(ctx, w, in, in.Commit)
	if !ok {
		return
	}
	if in.Approve != c.Model.SHA256 {
		respond(w, 409, map[string]string{"error": "hub_approval_required"})
		return
	}
	if _, err := catalog.CheckHub(c.Profile); err != nil {
		respond(w, 409, map[string]string{"error": err.Error()})
		return
	}
	profile, _ := json.Marshal(c.Profile)
	if s.store.AddHubModel(ctx, c.Model, string(profile)) != nil {
		deny(w, 503)
		return
	}
	if err := catalog.AddHub(c.Profile); err != nil {
		respond(w, 409, map[string]string{"error": err.Error()})
		return
	}
	e := event.FromContext(ctx)
	e.Type, e.Model, e.Revision, e.ModelCommit, e.ModelSHA256, e.Outcome, e.Status =
		"model.hub_approved", c.Model.ID, c.Model.Repository+"/"+c.Model.Filename, c.Model.Commit, c.Model.SHA256, "hub", 201
	_ = s.store.Append(ctx, e)
	respond(w, 201, c)
}

// resolveHub parses and resolves the request; it has answered the caller itself when ok is false.
func (s *Service) resolveHub(ctx context.Context, w http.ResponseWriter, in hubRequest, commit string) (catalog.HubCandidate, bool) {
	ref, err := catalog.ParseHubRef(in.Ref, in.File)
	if err != nil {
		respond(w, 400, map[string]string{"error": err.Error()})
		return catalog.HubCandidate{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := catalog.ResolveHub(ctx, &http.Client{Timeout: 20 * time.Second}, s.hubBase, ref, commit)
	var ambiguous *catalog.HubAmbiguousError
	switch {
	case errors.As(err, &ambiguous):
		respond(w, 409, map[string]any{"error": err.Error(), "files": ambiguous.Files})
	case err != nil:
		status := 422 // the repository is reachable but not usable; catalog_* means Hugging Face itself was not
		if strings.HasPrefix(err.Error(), "catalog_") {
			status = 502
		}
		respond(w, status, map[string]string{"error": err.Error()})
	default:
		return c, true
	}
	return c, false
}
