package main

import (
	"errors"
	"testing"
)

func TestEnableLingerFailureReportsUnavailable(t *testing.T) {
	t.Parallel()
	fail := func(string, ...string) error { return errors.New("denied") }
	if err := enableLinger(fail, "alice"); err == nil || err.Error() != "linger_unavailable" {
		t.Fatalf("err = %v", err)
	}
	var got []string
	ok := func(name string, args ...string) error { got = append([]string{name}, args...); return nil }
	if err := enableLinger(ok, "alice"); err != nil || len(got) != 3 || got[2] != "alice" {
		t.Fatalf("err = %v, call = %v", err, got)
	}
	if enableLinger(ok, "") == nil {
		t.Fatal("empty user name accepted")
	}
}

func TestSystemdQuoteEscapesBackslashFirst(t *testing.T) {
	t.Parallel()
	if got := systemdQuote("a\\b\n\"%"); got != `"a\\b\n\"%%"` {
		t.Fatalf("quote = %s", got)
	}
}
