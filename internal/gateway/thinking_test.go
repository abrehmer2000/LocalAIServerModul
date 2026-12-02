package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Claude Code sends earlier thinking blocks back in later turns. The gateway accepts them
// in assistant turns, never forwards them, and keeps the user/assistant alternation intact.
func TestMessagesThinkingBlocksAreDroppedButTurnsKept(t *testing.T) {
	var got string
	url, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"engine-model","content":[{"type":"text","text":"ok"}],`+
			`"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1}}`)
	})
	body := `{"model":"chat","max_tokens":64,"messages":[` +
		`{"role":"user","content":"a"},` +
		`{"role":"assistant","content":[{"type":"thinking","thinking":"secret plan","signature":"sig"},{"type":"text","text":"answer"}]},` +
		`{"role":"user","content":"b"},` +
		`{"role":"assistant","content":[{"type":"redacted_thinking","data":"opaque"}]},` +
		`{"role":"user","content":"c"}]}`
	if code, resp := post(t, url, "/v1/messages", body); code != 200 {
		t.Fatal(code, resp)
	}
	if strings.Contains(got, "thinking") || strings.Contains(got, "secret plan") || strings.Contains(got, "opaque") {
		t.Fatal("thinking content forwarded:", got)
	}
	var fwd struct {
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(got), &fwd); err != nil {
		t.Fatal(err)
	}
	want := []string{"user", "assistant", "user", "assistant", "user"}
	if len(fwd.Messages) != len(want) {
		t.Fatalf("turns: got %d, want %d (%s)", len(fwd.Messages), len(want), got)
	}
	for i, m := range fwd.Messages {
		if m.Role != want[i] {
			t.Fatalf("turn %d is %s, want %s", i, m.Role, want[i])
		}
	}
	// Thinking blocks stay invalid outside assistant turns.
	bad := `{"model":"chat","max_tokens":8,"messages":[{"role":"user","content":[{"type":"thinking","thinking":"x","signature":"s"}]}]}`
	if code, _ := post(t, url, "/v1/messages", bad); code != 400 {
		t.Fatal("thinking in a user turn accepted:", code)
	}
}
