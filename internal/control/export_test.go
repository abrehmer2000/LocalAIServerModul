package control

import (
	"context"
	"localaiserver/internal/management"
	"net/http"
)

// SetResolverForTest replaces the network catalog lookup; it returns a restore func.
func SetResolverForTest(f func(ctx context.Context, c *http.Client, alias string) (management.Model, error)) func() {
	old := resolveModel
	resolveModel = f
	return func() { resolveModel = old }
}
