package control

import (
	"context"
	"path/filepath"
	"regexp"

	"localaiserver/internal/catalog"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

var localNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}\.gguf$`)

// validLocalReport bounds the agent-measured local file fields; they are untrusted until an operator approves the hash.
func validLocalReport(r management.Report) bool {
	okHash := r.LocalSHA256 == "" || (len(r.LocalSHA256) == 64 && catalog.LocalCommit(r.LocalSHA256) != "")
	okErr := r.LocalError == "" || r.LocalError == management.ErrLocalInvalid || r.LocalError == management.ErrLocalUnreadable ||
		r.LocalError == management.ErrLocalUnusable
	okName := r.LocalName == "" || len(r.LocalName) <= 255
	return okHash && okErr && okName && r.LocalSize >= 0 && r.LocalSize < 100<<30 && r.LocalChecked >= 0 && r.LocalChecked < 100<<30
}

// localCandidate builds the model descriptor an agent offers for its own file; ok is false while the offer is incomplete.
func localCandidate(p catalog.Profile, r management.Report) (m management.Model, ok bool) {
	name := r.LocalName
	if p.Filename != "" {
		name = p.Filename
	}
	if r.LocalSHA256 == "" || r.LocalSize <= 0 || r.LocalError != "" || !localNamePattern.MatchString(filepath.Base(name)) {
		return m, false
	}
	m = management.Model{
		ID: p.Alias, Repository: p.Repository, Filename: name, Commit: catalog.LocalCommit(r.LocalSHA256),
		SHA256: r.LocalSHA256, Size: r.LocalSize, Embedding: p.Embedding,
	}
	return m, catalog.ValidModel(m)
}

// pinFromAgent pins the file the agent offers for alias, but only after the operator approved exactly its hash.
// Local-only entries have no other source; catalog entries use it when Hugging Face cannot be reached.
func (s *Service) pinFromAgent(ctx context.Context, nodeID, alias, approve string) (management.Model, int, string) {
	p, _ := catalog.Lookup(alias)
	s.mu.Lock()
	r := s.reports[nodeID]
	s.mu.Unlock()
	m, ok := localCandidate(p, r)
	if !ok {
		return m, 409, "local_model_not_ready"
	}
	if approve != m.SHA256 {
		return m, 409, "local_model_approval_required"
	}
	pinned, err := s.store.PinModel(ctx, m)
	if err != nil {
		return m, 503, ""
	}
	e := event.FromContext(ctx)
	e.Type, e.NodeID, e.Model, e.Revision, e.Outcome, e.Status = "model.local_approved", nodeID, alias, pinned.Commit, "local", 200
	_ = s.store.Append(ctx, e)
	return pinned, 0, ""
}

// localConflict reports whether the agent now offers a different file than the pinned local model.
func (s *Service) localConflict(nodeID string, m management.Model) bool {
	if !catalog.IsLocalCommit(m.Commit) {
		return false
	}
	s.mu.Lock()
	r := s.reports[nodeID]
	s.mu.Unlock()
	return r.LocalSHA256 != "" && r.LocalSHA256 != m.SHA256
}
