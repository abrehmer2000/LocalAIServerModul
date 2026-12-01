package control

import (
	"context"
	"testing"
	"time"
)

func TestRevocationsCachePositive(t *testing.T) {
	st := &fakeStore{active: map[string]bool{"n": true}}
	now := time.Unix(1000, 0)
	r := revocations{now: func() time.Time { return now }}
	for i := 0; i < 5; i++ {
		if !r.authorized(st, "n") {
			t.Fatal("expected authorized")
		}
	}
	if st.calls != 1 {
		t.Fatalf("store read %d times within the cache window", st.calls)
	}
	r.markRevoked("n")
	if r.authorized(st, "n") {
		t.Fatal("markRevoked must be immediate despite the cache")
	}
}

// blockingStore blocks until its context ends (a VACUUM INTO holding the only connection).
type blockingStore struct{ blocked bool }

func (b *blockingStore) Active(ctx context.Context, _ string) (bool, error) {
	if b.blocked {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return true, nil
}

func TestRevocationsBlockedStoreUsesStalePositive(t *testing.T) {
	st := &blockingStore{}
	now := time.Unix(1000, 0)
	r := revocations{now: func() time.Time { return now }}
	if !r.authorized(st, "n") {
		t.Fatal("expected authorized")
	}
	st.blocked = true
	now = now.Add(5 * time.Second) // cache expired, stale window still open
	if !r.authorized(st, "n") {
		t.Fatal("recent positive state must survive a blocked store")
	}
	now = now.Add(revocationStaleTTL) // too old now
	if r.authorized(st, "n") {
		t.Fatal("stale positive state must expire")
	}
	if r.authorized(st, "unknown") {
		t.Fatal("never-confirmed device must be denied when the store is blocked")
	}
}
