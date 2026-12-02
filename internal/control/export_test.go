package control

import (
	"context"
	"localaiserver/internal/management"
	"net/http"
)

// SetResolverForTest replaces the network catalog lookup of s.
func SetResolverForTest(s *Service, f func(ctx context.Context, c *http.Client, alias string) (management.Model, error)) {
	s.resolve = f
}
