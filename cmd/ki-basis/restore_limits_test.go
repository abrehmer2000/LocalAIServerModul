package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// shrinkRestoreLimits makes the database limit 1 MiB and every other file 1 KiB with plenty of free space.
func shrinkRestoreLimits(t *testing.T) {
	t.Helper()
	oldLimit, oldFree := restoreLimit, restoreFreeSpace
	restoreLimit = func(name string) uint64 {
		if name == "gateway.db" {
			return 1 << 20
		}
		return 1 << 10
	}
	restoreFreeSpace = func(string) (uint64, error) { return 1 << 40, nil }
	t.Cleanup(func() { restoreLimit, restoreFreeSpace = oldLimit, oldFree })
}

func entriesZip(t *testing.T, files map[string][]byte) *zip.ReadCloser {
	t.Helper()
	path := filepath.Join(t.TempDir(), "entries.zip")
	f, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(f)
	for name, data := range files {
		w, e := z.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		w.Write(data)
	}
	z.Close()
	f.Close()
	r, e := zip.OpenReader(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func TestRestoreAllowsLargeDatabaseButNotLargeOtherFiles(t *testing.T) {
	shrinkRestoreLimits(t)
	big := bytes.Repeat([]byte{0}, 100<<10)
	if _, _, e := extractBackupEntries(entriesZip(t, map[string][]byte{"gateway.db": big}), t.TempDir()); e != nil {
		t.Fatalf("large database refused: %v", e)
	}
	if _, _, e := extractBackupEntries(entriesZip(t, map[string][]byte{"config.json": big}), t.TempDir()); e == nil {
		t.Fatal("large config accepted")
	}
}

func TestRestoreReportsMissingFreeSpaceBeforeWriting(t *testing.T) {
	shrinkRestoreLimits(t)
	restoreFreeSpace = func(string) (uint64, error) { return restoreReserve, nil }
	dir := t.TempDir()
	_, _, e := extractBackupEntries(entriesZip(t, map[string][]byte{"gateway.db": make([]byte, 4096)}), dir)
	if !errors.Is(e, errNotEnoughSpace) {
		t.Fatalf("want errNotEnoughSpace, got %v", e)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatal("files written despite missing space")
	}
}

func TestRestoreRejectsZipBombWithUnderstatedSize(t *testing.T) {
	shrinkRestoreLimits(t)
	var packed bytes.Buffer
	fw, _ := flate.NewWriter(&packed, flate.BestCompression)
	fw.Write(make([]byte, 64<<10))
	fw.Close()
	path := filepath.Join(t.TempDir(), "bomb.zip")
	f, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(f)
	h := &zip.FileHeader{Name: "gateway.db", Method: zip.Deflate, CompressedSize64: uint64(packed.Len()), UncompressedSize64: 100}
	w, e := z.CreateRaw(h)
	if e != nil {
		t.Fatal(e)
	}
	w.Write(packed.Bytes())
	z.Close()
	f.Close()
	r, e := zip.OpenReader(path)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if _, _, e = extractBackupEntries(r, t.TempDir()); e == nil {
		t.Fatal("understated size accepted")
	}
}
