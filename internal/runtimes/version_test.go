package runtimes

import "testing"

func TestParseVersionAndMinimum(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		build  int
		semver [3]int
		ok     bool
		meets  bool
	}{
		{"old build", "version: 4567 (abc1234)\nbuilt with gcc", 4567, [3]int{}, true, false},
		{"min build", "version: 8000 (abc1234)", 8000, [3]int{}, true, true},
		{"new build", "version: 8123 (abc1234)", 8123, [3]int{}, true, true},
		{"b prefix", "version: b8100", 8100, [3]int{}, true, true},
		{"semver", "version: 1.0.0 (abc1234)", 0, [3]int{1, 0, 0}, true, true},
		{"semver v", "version: v1.2.3", 0, [3]int{1, 2, 3}, true, true},
		{"semver dev", "version: 1.1.0-dev (build 1, commit 779b413)", 0, [3]int{1, 1, 0}, true, true},
		{"garbage", "hello world", 0, [3]int{}, false, false},
		{"empty", "", 0, [3]int{}, false, false},
	}
	for _, c := range cases {
		b, s, ok := ParseVersion(c.in)
		if b != c.build || s != c.semver || ok != c.ok {
			t.Fatalf("%s: got %d %v %v", c.name, b, s, ok)
		}
		if ok && MeetsMinimum(b, s) != c.meets {
			t.Fatalf("%s: MeetsMinimum mismatch", c.name)
		}
	}
}
