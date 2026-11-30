package install

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			rel, _ := filepath.Rel(root, path)
			data, _ := os.ReadFile(path)
			out[filepath.ToSlash(rel)] = string(data)
		}
		return nil
	})
	return out
}

func TestBackupAndRestoreKeepExcludedModels(t *testing.T) {
	l := testLayout(t)
	models := filepath.Join(l.DataDir, "agent", "models")
	writeTree(t, l.DataDir, map[string]string{
		"Zentrale/gateway.db":     "v1",
		"agent/agent.json":        "identity",
		"agent/models/gemma.gguf": "weights",
		"launcher.json":           "config",
		"logs/zentrale.log":       "log",
		"launcher.lock":           "",
	})
	backup, err := BackupData(l, time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), models)
	if err != nil {
		t.Fatal(err)
	}
	got := readTree(t, backup)
	want := map[string]string{"Zentrale/gateway.db": "v1", "agent/agent.json": "identity", "launcher.json": "config"}
	if len(got) != len(want) {
		t.Fatalf("backup holds %v, want %v", got, want)
	}

	// The new version changes the database, adds a file and a model.
	writeTree(t, l.DataDir, map[string]string{
		"Zentrale/gateway.db":     "v2",
		"Zentrale/new-table.db":   "v2",
		"agent/models/other.gguf": "more weights",
	})
	if err := RestoreData(l, backup, models); err != nil {
		t.Fatal(err)
	}
	after := readTree(t, l.DataDir)
	checks := map[string]string{
		"Zentrale/gateway.db":     "v1",
		"agent/models/gemma.gguf": "weights",
		"agent/models/other.gguf": "more weights",
		"logs/zentrale.log":       "log",
	}
	for path, content := range checks {
		if after[path] != content {
			t.Errorf("%s = %q, want %q", path, after[path], content)
		}
	}
	if _, ok := after["Zentrale/new-table.db"]; ok {
		t.Error("file of the failed version survived the restore")
	}
}

func TestPruneBackupsKeepsTheNewest(t *testing.T) {
	l := testLayout(t)
	writeTree(t, l.DataDir, map[string]string{"launcher.json": "x"})
	for day := 1; day <= 5; day++ {
		if _, err := BackupData(l, time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	if err := PruneBackups(l, 3); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(l.DataDir, backupsDir))
	if len(entries) != 3 || entries[0].Name() != "20261103-000000" {
		t.Fatalf("backups %v", entries)
	}
}

func TestCommitAndRestorePrograms(t *testing.T) {
	l := testLayout(t)
	for _, version := range []string{"v1", "v2"} {
		staging := t.TempDir()
		writeTree(t, staging, map[string]string{"ki-basis": version})
		if err := Place(l, staging, installerBinary(t)); err != nil {
			t.Fatal(err)
		}
	}
	if err := RestorePrograms(l); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(l.ProgramDir, "ki-basis")); string(data) != "v1" {
		t.Fatalf("restored %q, want v1", data)
	}
	if err := RestorePrograms(l); err != ErrNoPrevious {
		t.Fatalf("second restore: %v", err)
	}
	staging := t.TempDir()
	writeTree(t, staging, map[string]string{"ki-basis": "v3"})
	if err := Place(l, staging, installerBinary(t)); err != nil {
		t.Fatal(err)
	}
	if err := CommitPrograms(l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.Root + ".previous"); !os.IsNotExist(err) {
		t.Fatal("previous installation kept after commit")
	}
}
