package pool

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAcquireAfterDropKeyIsRevoked(t *testing.T) {
	p := newQ(t, 2, 4)
	_, rel, err := p.AcquireWait(context.Background(), "m", Request{Key: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	rel(OutcomeOK)
	p.DropKey("k1")
	if _, _, err := p.AcquireWait(context.Background(), "m", Request{Key: "k1"}); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("err = %v, want ErrKeyRevoked", err)
	}
	// Other keys are unaffected, even with free capacity.
	_, rel, err = p.AcquireWait(context.Background(), "m", Request{Key: "k2"})
	if err != nil {
		t.Fatal(err)
	}
	rel(OutcomeOK)
}

func TestRevokedKeysExpire(t *testing.T) {
	p := newQ(t, 2, 4)
	p.DropKey("old")
	p.mu.Lock()
	p.revoked["old"] = time.Now().Add(-2 * revokedTTL)
	p.mu.Unlock()
	if _, rel, err := p.AcquireWait(context.Background(), "m", Request{Key: "old"}); err != nil {
		t.Fatalf("expired revocation still refuses: %v", err)
	} else {
		rel(OutcomeOK)
	}
	p.DropKey("new")
	p.mu.Lock()
	_, oldKept := p.revoked["old"]
	_, newKept := p.revoked["new"]
	p.mu.Unlock()
	if oldKept || !newKept {
		t.Fatalf("revoked after prune: old=%v new=%v", oldKept, newKept)
	}
	if _, _, err := p.AcquireWait(context.Background(), "m", Request{Key: "new"}); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("err = %v, want ErrKeyRevoked", err)
	}
}
