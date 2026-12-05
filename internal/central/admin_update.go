package central

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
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
	Proxy   string `json:"proxy"` // optional http(s) proxy; a Windows service has no proxy environment
}

// validProxy accepts an empty value or an http(s) URL with a host and no path.
func validProxy(p string) bool {
	if p == "" {
		return true
	}
	u, err := url.Parse(p)
	return len(p) <= 512 && err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.Path == "" && u.RawQuery == ""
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
	custom := s.URL
	if s.URL == "" {
		s.URL = buildinfo.UpdateURL
	}
	st := c.updater.Check(ctx, s.URL, s.Proxy, s.Enabled, force)
	st.URL, st.Proxy = custom, s.Proxy
	return st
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
		if dec.Decode(&in) != nil || len(in.URL) > 512 || (in.URL != "" && !strings.HasPrefix(in.URL, "https://")) ||
			!validProxy(in.Proxy) {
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
