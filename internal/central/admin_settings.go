package central

import "net/http"

// registerSettingsRoutes mounts network settings endpoints (P1-04) on the admin mux, which
// is already wrapped in the gateway's admin authentication.
func (c *central) registerSettingsRoutes(mux *http.ServeMux) {}
