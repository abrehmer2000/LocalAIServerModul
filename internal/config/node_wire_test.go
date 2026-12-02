package config

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestNodeMatchesWireDescriptor(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("../management/testdata/node.json")
	if err != nil {
		t.Fatal(err)
	}
	want = bytes.TrimSpace(want)
	var n Node
	if err := json.Unmarshal(want, &n); err != nil {
		t.Fatal(err)
	}
	d := n
	for name, v := range map[string]any{"config.Node": n, "management.NodeDescriptor": d} {
		got, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s JSON differs:\n got %s\nwant %s", name, got, want)
		}
	}
}
