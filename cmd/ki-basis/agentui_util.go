package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// apiError is a handler failure with a fixed, client-safe code.
type apiError struct {
	Status int
	Code   string
	Body   any
}

func (e *apiError) Error() string { return e.Code }

func newAPIError(status int, code string) *apiError { return &apiError{Status: status, Code: code} }

func writeAPIError(w http.ResponseWriter, e *apiError) {
	if e.Body != nil {
		writeLocalJSON(w, e.Status, e.Body)
		return
	}
	writeLocalJSON(w, e.Status, map[string]string{"error": e.Code})
}

// decodeBody reads exactly one JSON value and rejects unknown fields.
func decodeBody(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	return decoder.Decode(v) == nil && decoder.Decode(new(any)) == io.EOF
}

func openBrowser(address string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", address).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	default:
		_ = exec.Command("xdg-open", address).Start()
	}
}

func writeLocalJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writePrivate replaces path atomically so a crash never leaves a partial file.
func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// validateExistingModel accepts an absolute path of a regular (not symlinked) *.gguf file with the GGUF magic bytes.
func validateExistingModel(path string) error {
	if path == "" {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(path) || !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".gguf") || !hasGGUFMagic(path) {
		return errors.New("invalid existing model path")
	}
	return nil
}
