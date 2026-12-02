package apikey

import (
	"strings"
	"testing"
)

func TestNewMatchesHash(t *testing.T) {
	t.Parallel()
	plain, digest, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, Prefix) || len(plain) != 67 || len(digest) != 64 || Hash(plain) != digest {
		t.Fatalf("unexpected key shape: %q %q", plain, digest)
	}
	other, _, _ := New()
	if other == plain {
		t.Fatal("keys repeat")
	}
}
