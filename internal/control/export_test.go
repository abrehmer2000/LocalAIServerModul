package control

import (
	"context"
	"localaiserver/internal/management"
	"net/http"
)

// ValidReportForTest exposes the report bounds check.
func ValidReportForTest(r management.Report) bool { return validReport(r) }

// SetResolverForTest replaces the network catalog lookup of s.
func SetResolverForTest(s *Service, f func(ctx context.Context, c *http.Client, alias string) (management.Model, error)) {
	s.resolve = f
}

// SetHubBaseForTest points library lookups at a fake Hugging Face.
func SetHubBaseForTest(s *Service, base string) { s.hubBase = base }

// SetReportForTest stores the last report of node id, as a heartbeat would.
func SetReportForTest(s *Service, id string, r management.Report) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reports[id] = r
}

// PinnedForTest reports whether alias still has a pinned artifact.
func PinnedForTest(s *Service, alias string) bool {
	_, err := s.store.PinnedModel(context.Background(), alias)
	return err == nil
}

// SlotStartsForTest lists the nodes whose model starts by itself once they have joined.
func SlotStartsForTest(s *Service) map[string]string {
	starts, _ := s.store.SlotStarts(context.Background())
	m := map[string]string{}
	for id, st := range starts {
		m[id] = st.Approve
	}
	return m
}
