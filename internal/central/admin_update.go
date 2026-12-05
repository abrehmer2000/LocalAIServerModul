package central

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"localaiserver/internal/buildinfo"
	"localaiserver/internal/event"
	"localaiserver/internal/update"
)

const settingUpdate = "update_check"

// updateSetting is the persisted admin choice. Enabled by default; URL empty means the compiled-in default.
type updateSetting struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

func (c *central) loadUpdate(ctx context.Context) updateSetting {
	s := updateSetting{Enabled: true}
	if raw, ok, err := c.store.Setting(ctx, settingUpdate); err == nil && ok {
		_ = json.Unmarshal([]byte(raw), &s)
	}
	return s
}

// updateStatus checks at most once per 24 hours unless force is set.
func (c *central) updateStatus(ctx context.Context, force bool) update.Status {
	s := c.loadUpdate(ctx)
	if s.URL == "" {
		s.URL = buildinfo.UpdateURL
	}
	return c.updater.Check(ctx, s.URL, s.Enabled, force)
}

func (c *central) registerUpdateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/update", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, c.updateStatus(r.Context(), false))
	})
	mux.HandleFunc("POST /admin/update/check", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, c.updateStatus(r.Context(), true))
	})
	mux.HandleFunc("POST /admin/settings/update", func(w http.ResponseWriter, r *http.Request) {
		var in updateSetting
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || len(in.URL) > 512 || (in.URL != "" && !strings.HasPrefix(in.URL, "https://")) {
			writeError(w, http.StatusBadRequest, "invalid_update_settings")
			return
		}
		raw, _ := json.Marshal(in)
		if c.store.SetSetting(r.Context(), settingUpdate, string(raw), event.FromContext(r.Context()).Actor) != nil {
			writeError(w, http.StatusInternalServerError, "update_settings_failed")
			return
		}
		writeJSON(w, http.StatusOK, c.updateStatus(r.Context(), false))
	})
}
