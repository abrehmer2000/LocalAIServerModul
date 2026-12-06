package tunnel

import (
	"encoding/json"
	"net/http"
	"testing"

	"localaiserver/internal/management"
)

func TestLoadDeadlineHeaderToTask(t *testing.T) {
	for v, want := range map[string]int{"": 0, "abc": 0, "-5": 0, "0": 0, "90": 90} {
		h := http.Header{}
		h.Set(management.LoadDeadlineHeader, v)
		if got := loadDeadline(h); got != want {
			t.Errorf("%q = %d, want %d", v, got, want)
		}
	}
}

func TestTaskLoadDeadlineIsBackwardCompatible(t *testing.T) {
	var task Task
	if err := json.Unmarshal([]byte(`{"id":"a","path":"/v1/chat/completions","body":null}`), &task); err != nil || task.LoadDeadline != 0 {
		t.Error("old task without load_deadline", err, task.LoadDeadline)
	}
	b, _ := json.Marshal(Task{ID: "a", Path: "/v1/chat/completions"})
	if string(b) != `{"id":"a","path":"/v1/chat/completions","body":null}` {
		t.Errorf("zero deadline must not be sent: %s", b)
	}
}
