package central

import (
	"encoding/json"
	"errors"
	"localaiserver/internal/event"
	"net/http"
)

const maxSettingsBody = 4 << 10

// registerSettingsRoutes mounts the network settings endpoints on the admin mux, which is
// already wrapped in the gateway's admin authentication.
func (c *central) registerSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/settings/network", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, c.networkState(r.Context()))
	})
	// POST, not PUT: the loopback dashboard proxy forwards only GET and POST.
	mux.HandleFunc("POST /admin/settings/network", c.postNetwork)
	mux.HandleFunc("GET /admin/settings/ollama", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, c.ollamaState(r.Context()))
	})
	mux.HandleFunc("POST /admin/settings/ollama", c.postOllama)
}

func (c *central) postNetwork(w http.ResponseWriter, r *http.Request) {
	if !c.managed {
		writeError(w, http.StatusConflict, "managed_by_config_file")
		return
	}
	var in networkSetting
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		writeError(w, http.StatusBadRequest, "invalid_network_settings")
		return
	}
	in, err := validateNetwork(in, c.networkState(r.Context()).Port)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_network_settings")
		return
	}
	switch err = c.applyNetwork(r.Context(), in, event.FromContext(r.Context()).Actor); {
	case errors.Is(err, errPortInUse):
		writeError(w, http.StatusConflict, "port_in_use")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "network_change_failed")
	default:
		writeJSON(w, http.StatusOK, c.networkState(r.Context()))
	}
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
