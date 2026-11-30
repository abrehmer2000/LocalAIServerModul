package gobuild

import (
	"strings"
	"testing"
)

func TestTailKeepsEverythingBelowLimit(t *testing.T) {
	tl := newTail(10)
	tl.Write([]byte("abc"))
	tl.Write([]byte("def"))
	if got := tl.String(); got != "abcdef" {
		t.Fatalf("got %q", got)
	}
}

func TestTailKeepsOnlyTheEndAndMarksTruncation(t *testing.T) {
	tl := newTail(4)
	tl.Write([]byte("hello "))
	tl.Write([]byte("world"))
	if got := tl.String(); got != "…\norld" {
		t.Fatalf("got %q", got)
	}
}

func TestTailDropsSplitMultiByteCharacter(t *testing.T) {
	tl := newTail(3)
	tl.Write([]byte("xü!!")) // ü is two bytes; the limit cuts it in half
	got := tl.String()
	if !strings.HasSuffix(got, "!!") || strings.ContainsRune(got, '�') {
		t.Fatalf("got %q", got)
	}
}
