package control

import (
	"context"
	"testing"

	"localaiserver/internal/audit"
	"localaiserver/internal/config"
)

type fakeStore struct {
	calls int
	devs  []audit.Device
}

func (f *fakeStore) Devices(context.Context) ([]audit.Device, error) { f.calls++; return f.devs, nil }

func TestRevocationCacheAvoidsDB(t *testing.T) {
	st := &fakeStore{devs: []audit.Device{{Node: config.Node{ID: "n"}}}}
	var r revocations
	for i := 0; i < 100; i++ {
		if !r.authorized(st, "n") {
			t.Fatal("expected authorized")
		}
	}
	if st.calls != 1 {
		t.Fatalf("store read %d times", st.calls)
	}
	r.markRevoked("n")
	if r.authorized(st, "n") || st.calls != 1 {
		t.Fatalf("revoked node still authorized or DB read (calls=%d)", st.calls)
	}
	if r.authorized(st, "missing") {
		t.Fatal("unknown device authorized")
	}
}
