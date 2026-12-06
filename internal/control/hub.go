package control

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/store"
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
	for _, alias := range catalog.SetHub(profiles) {
		slog.Warn("Modellbibliothek: Eintrag kollidiert mit einem anderen Modell oder ist unvollständig, übersprungen", "alias", alias)
	}
	return nil
}

type hubRequest struct {
	Ref  string `json:"ref"`  // hf.co/<owner>/<repo>:<quant> or <owner>/<repo>
	File string `json:"file"` // optional exact .gguf name
	// Approve confirms the SHA-256 shown by the resolve step; Commit pins the revision that was shown.
	Commit  string `json:"commit"`
	Approve string `json:"approve_sha256"`
	// AcceptUnknownLicense confirms a model whose repository names no licence.
	AcceptUnknownLicense bool `json:"accept_unknown_license"`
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
	if c.Profile.License == catalog.LicenseUnknown && !in.AcceptUnknownLicense {
		respond(w, 409, map[string]string{"error": "hub_license_unconfirmed"})
		return
	}
	// Two approvals of one alias must not interleave between the check, the database and the catalog.
	s.hubMu.Lock()
	defer s.hubMu.Unlock()
	if _, err := catalog.CheckHub(c.Profile); err != nil {
		respond(w, 409, map[string]string{"error": err.Error()})
		return
	}
	profile, _ := json.Marshal(c.Profile)
	switch err := s.store.AddHubModel(ctx, c.Model, string(profile)); {
	case errors.Is(err, store.ErrHubAliasTaken):
		respond(w, 409, map[string]string{"error": "hub_alias_taken"})
		return
	case err != nil:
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

// hubRemove takes a library model out of the catalog, but only while no server, plan or pending slot grant uses it.
func (s *Service) hubRemove(w http.ResponseWriter, r *http.Request) {
	alias := r.PathValue("alias")
	ctx := r.Context()
	s.hubMu.Lock()
	defer s.hubMu.Unlock()
	p, inCatalog := catalog.Lookup(alias)
	if inCatalog && p.Source != catalog.HubSource {
		respond(w, 404, map[string]string{"error": "hub_model_not_found"})
		return
	}
	users, err := s.hubModelUsers(ctx, alias)
	switch {
	case err != nil:
		deny(w, 503)
		return
	case len(users) > 0:
		respond(w, 409, map[string]any{"error": "hub_model_in_use", "used_by": users})
		return
	}
	// An entry skipped at start exists only in the database; it must stay removable or it blocks its alias for good.
	existed, err := s.store.RemoveHubModel(ctx, alias)
	switch {
	case err != nil:
		deny(w, 503)
		return
	case !existed && !inCatalog:
		respond(w, 404, map[string]string{"error": "hub_model_not_found"})
		return
	}
	catalog.RemoveHub(alias)
	e := event.FromContext(ctx)
	e.Type, e.Model, e.Outcome, e.Status = "model.hub_removed", alias, "hub", 200
	_ = s.store.Append(ctx, e)
	respond(w, 200, map[string]string{"removed": alias})
}

// hubModelUsers lists the servers whose model, plan or pending slot grant is alias.
func (s *Service) hubModelUsers(ctx context.Context, alias string) ([]string, error) {
	devices, err := s.store.Devices(ctx)
	if err != nil {
		return nil, err
	}
	var users []string
	for _, d := range devices {
		if d.Revoked {
			continue
		}
		if plan, _ := s.store.Plan(ctx, d.Node.ID); d.Node.Model == alias || plan != nil && plan.Model.ID == alias {
			users = append(users, d.Node.ID)
		}
	}
	grants, err := s.store.SlotGrants(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		if g.Model == alias && !slices.Contains(users, g.NodeID) {
			users = append(users, g.NodeID)
		}
	}
	return users, nil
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

// modelRefusal names why node n cannot run its catalog model ("" = it can): the model is unknown, or it belongs to the
// open library and the agent has switched those off.
func (s *Service) modelRefusal(n config.Node) string {
	p, ok := catalog.Lookup(n.Model)
	if !ok {
		return "model_not_in_catalog"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Source == catalog.HubSource && s.reports[n.ID].NoHubModels {
		return "hub_models_disabled"
	}
	return ""
}
