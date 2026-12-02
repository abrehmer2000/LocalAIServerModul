package main

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"

	"localaiserver/internal/agent"
	"localaiserver/internal/runtimes"
)

// extractRuntime unpacks an operator-selected runtime archive; see runtimes.Extract for the safety checks.
func extractRuntime(file, directory string) (string, error) { return runtimes.Extract(file, directory) }

func (a *localAgent) importRuntime(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Never replace a running engine's libraries. New packages are private and
	// versioned; settings select them only after a successful launch probe.
	stage, e := os.MkdirTemp(a.dir, "runtime-")
	if e != nil {
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
		return
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(stage)
		}
	}()
	f, e := os.CreateTemp(a.dir, ".runtime-upload-")
	if e != nil {
		writeLocalJSON(w, 500, map[string]string{"error": "storage_failed"})
		return
	}
	name := f.Name()
	defer os.Remove(name)
	_, e = io.Copy(f, http.MaxBytesReader(w, r.Body, 1<<30))
	ce := f.Close()
	if e != nil || ce != nil {
		writeLocalJSON(w, 400, map[string]string{"error": "runtime_upload_failed"})
		return
	}
	binary, e := extractRuntime(name, stage)
	if e != nil {
		writeLocalJSON(w, 400, map[string]string{"error": "runtime_archive_invalid"})
		return
	}
	known, e := runtimes.CheckBinary(r.Context(), binary, agent.RuntimeEnvironment(binary))
	switch {
	case errors.Is(e, runtimes.ErrTooOld):
		writeLocalJSON(w, 400, map[string]string{
			"error": "runtime_too_old",
			"message": "Die llama.cpp-Laufzeit ist zu alt. Mindestens " + runtimes.MinimumDisplay +
				" ist erforderlich (--fit, -fa on, --kv-unified, --jinja, --metrics, --n-cpu-moe, /v1/messages).",
		})
		return
	case e != nil:
		writeLocalJSON(w, 400, map[string]string{"error": "runtime_incompatible"})
		return
	case !known:
		// Custom or patched builds may print no parsable version. Do not block
		// operators; the launch probe still catches unsupported flags.
		slog.Warn("llama-server version not recognised; minimum not enforced", "event", "llama_version_unparsed",
			"minimum", runtimes.MinimumDisplay)
	}
	keep = true
	writeLocalJSON(w, 201, map[string]string{"binary": binary})
}
