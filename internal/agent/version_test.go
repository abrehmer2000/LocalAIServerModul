package agent

import "testing"

func TestParseEngineVersion(t *testing.T) {
	cases := []struct {
		in    string
		build int
		sem   [3]int
		ok    bool
		min   bool
	}{
		{"version: 1.1.0-dev (build 1, commit 779b413)", 0, [3]int{1, 1, 0}, true, true},
		{"version: 7867 (abc1234)", 7867, [3]int{}, true, false},
		{"version: b8123 (x)", 8123, [3]int{}, true, true},
		{"load_backend: loaded CPU\nversion: 1.0.0 (abc)\nbuilt with gcc", 0, [3]int{1, 0, 0}, true, true},
		{"nothing here", 0, [3]int{}, false, false},
	}
	for _, c := range cases {
		b, s, ok := parseEngineVersion(c.in)
		if b != c.build || s != c.sem || ok != c.ok || (ok && engineVersionOK(b, s) != c.min) {
			t.Errorf("%q: %d %v %v", c.in, b, s, ok)
		}
	}
}
