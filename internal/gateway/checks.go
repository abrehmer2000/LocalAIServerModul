package gateway

// Request checks shared by the chat, completions and embeddings endpoints.

import (
	"localaiserver/internal/catalog"
	"localaiserver/internal/event"
	"net/http"
	"slices"
	"strings"
)

// isEmbeddingModel reports whether alias is a catalog embedding model or served by a node flagged as embedding;
// unknown aliases count as chat models.
func (g *Gateway) isEmbeddingModel(alias string) bool {
	if p, ok := catalog.Lookup(alias); ok && p.Embedding {
		return true
	}
	return g.pool.IsEmbedding(alias)
}

// requireJSON answers 415 unless the request carries a JSON Content-Type.
func (g *Gateway) requireJSON(w http.ResponseWriter, r *http.Request, e event.Event) bool {
	if ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]; ct != "application/json" {
		g.reject(w, e, 415, "invalid_content_type", "Content-Type application/json erforderlich (curl: -H 'Content-Type: application/json')")
		return false
	}
	return true
}

// checkUser enforces that a body user matches X-User-ID; it answers the client on mismatch.
func (g *Gateway) checkUser(w http.ResponseWriter, e event.Event, user string) bool {
	if user != "" && e.SubUser != "" && user != e.SubUser {
		g.reject(w, e, 400, "user_mismatch", "Das Feld user im Body muss mit X-User-ID übereinstimmen")
		return false
	}
	return true
}

// checkModel answers 404 for an unserved model and 400 when the model kind does not fit the endpoint.
func (g *Gateway) checkModel(w http.ResponseWriter, e event.Event, model string, wantEmbedding bool) bool {
	if !g.pool.Has(model) {
		g.reject(w, e, 404, "model_not_found", g.unknownModelMsg())
		return false
	}
	switch g.isEmbeddingModel(model) {
	case wantEmbedding:
		return true
	case true:
		g.reject(w, e, 400, "model_is_embedding", "Embedding-Modell: nur über /v1/embeddings nutzbar; für Chat ein anderes Modell wählen")
	default:
		names := slices.DeleteFunc(g.pool.Models(), func(m string) bool { return !g.isEmbeddingModel(m) })
		slices.Sort(names)
		list := "derzeit ist kein Embedding-Modell bereit"
		if len(names) > 0 {
			list = "bereit: " + strings.Join(names[:min(len(names), maxListedModels)], ", ")
		}
		g.reject(w, e, 400, "model_not_embedding", "Kein Embedding-Modell; "+list)
	}
	return false
}
