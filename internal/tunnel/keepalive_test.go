package tunnel

import (
	"encoding/json"
	"net/http"
	"testing"

	"localaiserver/internal/management"
)

func TestKeepAliveHeaderToTask(t *testing.T) {
	maxKA := management.MaxKeepAliveSeconds
	for v, want := range map[string]int{"": 0, "abc": 0, "-1": management.KeepAliveUnload, "-2": 0, "0": 0, "120": 120, "999999": maxKA} {
		h := http.Header{}
		h.Set(management.KeepAliveHeader, v)
		if got := keepAlive(h); got != want {
			t.Errorf("%q = %d, want %d", v, got, want)
		}
	}
}

func TestTaskKeepAliveIsBackwardCompatible(t *testing.T) {
	b, _ := json.Marshal(Task{ID: "a", Path: "/v1/chat/completions"})
	if string(b) != `{"id":"a","path":"/v1/chat/completions","body":null}` {
		t.Errorf("an unset keep_alive must not appear: %s", b)
	}
	var task Task
	if err := json.Unmarshal([]byte(`{"id":"a","path":"/v1/chat/completions","body":null}`), &task); err != nil || task.KeepAlive != 0 {
		t.Error("old task without keep_alive", err, task.KeepAlive)
	}
}
