package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSettingRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err = st.SetSetting(context.Background(), "ui_port", "3001"); err != nil {
		t.Fatal(err)
	}
	if v, ok := ReadSetting(path, "ui_port"); !ok || v != "3001" {
		t.Fatalf("got %q %v", v, ok)
	}
	if _, ok := ReadSetting(path, "missing"); ok {
		t.Fatal("missing key reported present")
	}
	if _, ok := ReadSetting(filepath.Join(t.TempDir(), "none.db"), "ui_port"); ok {
		t.Fatal("missing database reported a value")
	}
}
