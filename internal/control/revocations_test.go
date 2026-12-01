package control

import (
	"context"
	"errors"
	"localaiserver/internal/pool"
	"testing"
)

type fakeStore struct {
	calls  int
	active map[string]bool
	err    error
}

func (f *fakeStore) Active(_ context.Context, id string) (bool, error) {
	f.calls++
	return f.active[id], f.err
}

func TestRevocationIsImmediateStickyAndFailsClosed(t *testing.T) {
	st := &fakeStore{active: map[string]bool{"n": true}}
	var r revocations
	if r.authorized(st, "n") != pool.AuthYes {
		t.Fatal("active device denied")
	}
	// Revoked by another process (the CLI): the very next check must deny.
	st.active["n"] = false
	if r.authorized(st, "n") != pool.AuthRevoked {
		t.Fatal("out-of-process revocation not applied on the next check")
	}
	// Sticky: even if the store later claims the device is active, it stays denied
	// and the store is not consulted again.
	st.active["n"] = true
	calls := st.calls
	if r.authorized(st, "n") != pool.AuthRevoked || st.calls != calls {
		t.Fatal("revoked device authorized again or store re-read")
	}
	r.markRevoked("m")
	if r.authorized(st, "m") != pool.AuthRevoked {
		t.Fatal("admin revocation not applied")
	}
	st.err = errors.New("db down")
	st.active["x"] = true
	if r.authorized(st, "x") != pool.AuthUnknown {
		t.Fatal("a failed lookup must be unknown, not authorized or revoked")
	}
}
