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
