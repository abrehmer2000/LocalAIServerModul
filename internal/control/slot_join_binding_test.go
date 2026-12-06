package control_test

import (
	"context"
	"crypto/tls"
	"path/filepath"
	"testing"

	"localaiserver/internal/agent"
	"localaiserver/internal/management"
)

// joinSlot enrolls with a slot token the way a slot host does: over mTLS with the certificate of the machine's state file.
// An empty machineState joins without a client certificate.
func (f *fixture) joinSlot(machineState, token, state string) error {
	f.t.Helper()
	if machineState == "" {
		return agent.Join(context.Background(), f.server.URL, token, f.c.ControlCACert, state)
	}
	st, err := agent.Load(machineState)
	if err != nil {
		f.t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(st.Identity.Certificate), []byte(st.PrivateKey))
	if err != nil {
		f.t.Fatal(err)
	}
	return agent.JoinWithCertificate(context.Background(), f.server.URL, token, f.c.ControlCACert, state, &pair)
}

func TestSlotJoinBoundToParentCertificate(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-7", 1)
	other := f.enrollWithCapacity("par-8", 1)
	f.capable(parent)
	f.addModel("par-7", `{"model":"gemma-4-e2b"}`)
	token := f.beat(parent, management.Heartbeat{}).SlotGrants[0].Token

	if f.joinSlot("", token, filepath.Join(f.dir, "a.json")) == nil {
		t.Fatal("slot token accepted without a client certificate")
	}
	if f.joinSlot(other, token, filepath.Join(f.dir, "b.json")) == nil {
		t.Fatal("slot token accepted with a foreign device certificate")
	}
	if err := f.joinSlot(parent, token, filepath.Join(f.dir, "c.json")); err != nil {
		t.Fatalf("refused attempts must not consume the token: %v", err)
	}
}

func TestSlotGrantTokenClearedWhenGrantFails(t *testing.T) {
	f := adminFixture(t)
	parent := f.enrollWithCapacity("par-9", 1)
	f.capable(parent)
	_, out := f.addModel("par-9", `{"model":"gemma-4-e2b"}`)
	id := out["node_id"].(string)
	if g, _ := f.store.SlotGrants(context.Background()); len(g) != 1 || g[0].Token == "" {
		t.Fatalf("pending grant must hold its token: %+v", g)
	}
	f.beat(parent, management.Heartbeat{SlotAcks: []management.SlotAck{{NodeID: id, ErrorCode: management.SlotErrorJoin}}})
	if g, _ := f.store.SlotGrants(context.Background()); len(g) != 1 || g[0].State != "failed" || g[0].Token != "" {
		t.Fatalf("failed grant keeps its token: %+v", g)
	}
}
