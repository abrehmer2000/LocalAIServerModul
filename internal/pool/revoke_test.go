package pool

import (
	"context"
	"errors"
	"testing"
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
