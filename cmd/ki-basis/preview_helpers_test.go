package main

import (
	"localaiserver/internal/central"
	"net/http"
)

// previewHandler exposes only status reads. Inference and control routes are never forwarded.
func previewHandler(backend string, caFile string) (http.Handler, error) {
	return central.BrowserHandler(backend, caFile, false)
}
