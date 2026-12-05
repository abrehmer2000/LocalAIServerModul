package pki

import (
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

var pkiFiles = []string{"ca.crt", "ca.key", "gateway.crt", "gateway.key"}

func copyDir(t *testing.T, from string) string {
	t.Helper()
	to := t.TempDir()
	for _, n := range pkiFiles {
		data, err := os.ReadFile(filepath.Join(from, n))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(to, n), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return to
}

// assertConsistent checks that the directory loads and has no leftovers; it returns the CA certificate.
func assertConsistent(t *testing.T, dir string) string {
	t.Helper()
	if _, err := Load(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key")); err != nil {
		t.Fatal("CA does not load:", err)
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(dir, "gateway.crt"), filepath.Join(dir, "gateway.key")); err != nil {
		t.Fatal("gateway does not load:", err)
	}
	if stray, _ := filepath.Glob(filepath.Join(dir, ".pki-*")); len(stray) > 0 {
		t.Fatal("journal left behind:", stray)
	}
	if stray, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(stray) > 0 {
		t.Fatal("stray files:", stray)
	}
	ca, _ := os.ReadFile(filepath.Join(dir, "ca.crt"))
	return string(ca)
}

func TestReplaceFilesRecoversFromCrashAfterEachRename(t *testing.T) {
	oldSrc, newSrc := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	for _, d := range []string{oldSrc, newSrc} {
		if err := Init(d, "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}
	newCA, _ := os.ReadFile(filepath.Join(newSrc, "ca.crt"))
	t.Cleanup(func() { afterRename = nil })
	for crashAt := range pkiFiles {
		dir := copyDir(t, oldSrc)
		files := map[string][]byte{}
		for _, n := range pkiFiles {
			files[filepath.Join(dir, n)], _ = os.ReadFile(filepath.Join(newSrc, n))
		}
		afterRename = func(i int) error {
			if i == crashAt {
				return errors.New("crash")
			}
			return nil
		}
		if err := replaceFiles(files); err == nil {
			t.Fatalf("crash %d not injected", crashAt)
		}
		afterRename = nil
		if err := Recover(dir); err != nil {
			t.Fatal(err)
		}
		if ca := assertConsistent(t, dir); ca != string(newCA) {
			t.Fatalf("crash after rename %d: recovery did not finish the swap", crashAt)
		}
	}
}

func TestRecoverDiscardsUncommittedFiles(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a")
	if err := Init(src, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	dir := copyDir(t, src)
	before, _ := os.ReadFile(filepath.Join(dir, "ca.crt"))
	_ = os.WriteFile(filepath.Join(dir, "ca.crt.new"), []byte("half written"), 0o600)
	if err := Recover(dir); err != nil {
		t.Fatal(err)
	}
	if ca := assertConsistent(t, dir); ca != string(before) {
		t.Fatal("CA changed without a journal")
	}
}

func TestReissueGatewayRecoversFromFailedSwap(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Init(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { afterRename = nil })
	afterRename = func(int) error { return errors.New("access denied") }
	if err := ReissueGateway(dir, nil); err == nil {
		t.Fatal("failure not injected")
	}
	afterRename = nil
	if err := ReissueGateway(dir, nil); err != nil {
		t.Fatalf("reissue after failed swap: %v", err)
	}
	assertConsistent(t, dir)
}
