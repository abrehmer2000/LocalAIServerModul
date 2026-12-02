package event

import (
	"context"
	"encoding/json"
	"testing"
)

func TestContextRoundTripAndEmptyDefault(t *testing.T) {
	if e := FromContext(context.Background()); e != (Event{}) {
		t.Fatalf("empty context must yield zero event, got %+v", e)
	}
	tok := int64(7)
	want := Event{Type: "chat", KeyID: "k", Model: "m", Status: 200, PromptTokens: &tok}
	got := FromContext(WithContext(context.Background(), want))
	if got.Type != "chat" || got.KeyID != "k" || got.Status != 200 || got.PromptTokens == nil || *got.PromptTokens != 7 {
		t.Fatalf("round trip lost data: %+v", got)
	}
	// An inner value shadows the outer one.
	inner := FromContext(WithContext(WithContext(context.Background(), want), Event{Type: "inner"}))
	if inner.Type != "inner" {
		t.Fatalf("got %q", inner.Type)
	}
}

// The audit contract is metadata only: optional fields are omitted, and a zero token count
// stays distinguishable from "not reported".
func TestJSONOmitsUnsetFieldsButKeepsZeroTokens(t *testing.T) {
	b, _ := json.Marshal(Event{Type: "x"})
	if string(b) != `{"type":"x"}` {
		t.Fatalf("got %s", b)
	}
	zero := int64(0)
	b, _ = json.Marshal(Event{Type: "x", PromptTokens: &zero})
	if string(b) != `{"type":"x","prompt_tokens":0}` {
		t.Fatalf("got %s", b)
	}
}
