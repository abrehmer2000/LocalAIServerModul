package gateway

import "net/http"

// errorCodeHeader names the error in the vocabulary shared by all gateway variants. The body keeps its own, finer
// code, so existing clients are unaffected; /v1/messages has no code in the body and is told apart by this header.
const errorCodeHeader = "X-Error-Code"

// sharedCode maps a body code to the shared vocabulary; codes that already match are returned unchanged.
func sharedCode(code string) string {
	switch code {
	case "invalid_api_key", "key_revoked":
		return "unauthorized"
	case "admin_required", "cross_site_request":
		return "forbidden"
	case "context_too_large":
		return "context_length_exceeded"
	case "model_has_no_vision":
		return "vision_not_supported"
	case "invalid_user_id", "invalid_content_type", "user_mismatch", "not_found", "request_too_large",
		"model_is_embedding", "model_not_embedding":
		return "invalid_request"
	case "audit_unavailable", "upstream_unavailable", "shutting_down", "insufficient_memory_slot":
		return "model_unavailable"
	case "invalid_upstream", "upstream_rejected", "stream_interrupted", "internal_error":
		return "upstream_failure"
	case "timeout_or_cancelled":
		return "timeout"
	case "client_cancelled":
		return "client_disconnect"
	}
	return code
}

func setErrorCode(w http.ResponseWriter, code string) {
	w.Header().Set(errorCodeHeader, sharedCode(code))
}
