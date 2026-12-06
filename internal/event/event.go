// Package event defines the metadata-only audit contract independently of storage.
package event

import (
	"context"
	"errors"
)

// ErrTransient marks an Append failure that wrote nothing and says nothing about the store's health
// (waiting for a lock timed out); the request fails, but the audit is not considered broken.
var ErrTransient = errors.New("audit temporarily unavailable")

// Event carries the metadata of one request for audit and logs; it never holds content.
type Event struct {
	Actor            string `json:"actor,omitempty"`
	RequestID        string `json:"request_id,omitempty"`
	Type             string `json:"type"`
	KeyID            string `json:"key_id,omitempty"`
	UserID           string `json:"user_id,omitempty"`
	SubUser          string `json:"sub_user,omitempty"`
	Model            string `json:"model,omitempty"`
	Revision         string `json:"revision,omitempty"`
	ModelCommit      string `json:"model_commit,omitempty"`
	ModelSHA256      string `json:"model_sha256,omitempty"`
	NodeID           string `json:"node_id,omitempty"`
	Status           int    `json:"status,omitempty"`
	Outcome          string `json:"outcome,omitempty"`
	DurationMS       int64  `json:"duration_ms,omitempty"`
	PromptTokens     *int64 `json:"prompt_tokens,omitempty"`
	CompletionTokens *int64 `json:"completion_tokens,omitempty"`
	// IgnoredFields names request fields that were accepted but dropped; never their values.
	IgnoredFields string `json:"ignored_fields,omitempty"`
	// Count and SourceIPs are set only by the auth.rejected_summary event (rejections in the window, a few source IPs).
	Count     int    `json:"count,omitempty"`
	SourceIPs string `json:"source_ips,omitempty"`
}

type contextKey struct{}

// WithContext returns ctx carrying e.
func WithContext(ctx context.Context, e Event) context.Context {
	return context.WithValue(ctx, contextKey{}, e)
}

// FromContext returns the Event stored in ctx, or the zero Event.
func FromContext(ctx context.Context) Event { e, _ := ctx.Value(contextKey{}).(Event); return e }
