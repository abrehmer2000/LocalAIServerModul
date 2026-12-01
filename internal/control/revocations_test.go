package control

import (
	"context"
	"errors"
	"testing"
	"time"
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

func TestRevocationsCheckStoreAndStaySticky(t *testing.T) {
	st := &fakeStore{active: map[string]bool{"n": true}}
	now := time.Unix(1000, 0)
	r := revocations{now: func() time.Time { return now }}
	if !r.authorized(st, "n") {
		t.Fatal("expected authorized")
	}
	now = now.Add(2 * revocationCacheTTL)
	st.active["n"] = false // revoked out of process: applies once the cache entry expires
	if r.authorized(st, "n") {
		t.Fatal("out-of-process revocation not applied immediately")
	}
	st.active["n"], st.err = true, nil
	calls := st.calls
	if r.authorized(st, "n") || st.calls != calls {
		t.Fatal("revoked device became authorized again or store was re-read")
	}
	r.markRevoked("m")
	if r.authorized(st, "m") {
		t.Fatal("admin revocation not applied")
	}
	st.err = errors.New("db down")
	if r.authorized(st, "x") {
		t.Fatal("read failure must deny")
	}
}
