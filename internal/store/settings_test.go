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
	if err = st.SetSetting(context.Background(), "ui_port", "3001", ""); err != nil {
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

func TestSettingAuditedWithActor(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err = st.SetSetting(ctx, "network", `{"secret":"x"}`, "admin:ops"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := st.Setting(ctx, "network"); err != nil || !ok || v != `{"secret":"x"}` {
		t.Fatalf("got %q %v %v", v, ok, err)
	}
	if _, ok, _ := st.Setting(ctx, "absent"); ok {
		t.Fatal("absent key reported present")
	}
	records, err := st.Recent(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Event.Type != "admin.settings_changed" || records[0].Event.Outcome != "network" ||
		records[0].Event.Actor != "admin:ops" {
		t.Fatalf("audit = %+v", records)
	}
}
