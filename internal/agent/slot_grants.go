package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"localaiserver/internal/management"
)

const slotJoinTimeout = 20 * time.Second

var errInvalidGrant = errors.New("invalid_slot_grant")

// slotMeta is what a slot granted by the central needs besides its identity.
type slotMeta struct {
	ExistingModel string `json:"existing_model,omitempty"`
}

func slotMetaPath(dir string, k int) string {
	return filepath.Join(filepath.Dir(SlotStatePath(dir, k)), "slot.json")
}

func (h *SlotHost) loadMeta(k int) slotMeta {
	var m slotMeta
	if data, err := os.ReadFile(slotMetaPath(h.dir, k)); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	return m
}

// SavedSlots lists the granted slots (2 and up) that were enrolled in an earlier run and must start again.
func (h *SlotHost) SavedSlots() []SlotSpec {
	var specs []SlotSpec
	for k := 2; k < MaxSlots; k++ {
		if h.HasState(k) {
			specs = append(specs, SlotSpec{Index: k, ExistingModel: h.loadMeta(k).ExistingModel})
		}
	}
	return specs
}

// syncSlots applies one heartbeat answer of the main node: stop revoked slot devices first (this frees their slot
// and memory), then enroll and start the granted ones. Gateway and CA are those of the main node.
func (h *SlotHost) syncSlots(ctx context.Context, main *Runner, grants []management.SlotGrant, revoked []string) {
	for _, id := range revoked {
		h.dropSlot(id)
	}
	for _, g := range grants {
		if err := h.addSlot(ctx, main, g); err != nil {
			slog.Warn("model slot not started", "slot", g.Slot, "node_id", g.NodeID, "error", err)
		}
	}
}

// dropSlot stops and forgets the slot whose node is id; any other id is ignored.
func (h *SlotHost) dropSlot(id string) {
	for k := 2; k < MaxSlots; k++ {
		st, err := Load(SlotStatePath(h.dir, k))
		if err != nil || st.Identity.Node.ID != id {
			continue
		}
		h.stopSlot(k)
		_ = os.RemoveAll(filepath.Dir(SlotStatePath(h.dir, k)))
	}
}

// stopSlot stops slot k, waits for its engine to exit and frees its memory in the ledger.
func (h *SlotHost) stopSlot(k int) {
	h.mu.Lock()
	s := h.slots[k]
	delete(h.slots, k)
	h.mu.Unlock()
	if s != nil {
		s.cancel()
		<-s.done
	}
	h.Ledger.Remove(k)
}

func (h *SlotHost) addSlot(ctx context.Context, main *Runner, g management.SlotGrant) error {
	k := g.Slot
	if k < 2 || k >= MaxSlots || g.Token == "" || h.HasState(k) {
		return errInvalidGrant
	}
	h.mu.Lock()
	hostCtx := h.ctx
	h.mu.Unlock()
	state := SlotStatePath(h.dir, k)
	if err := os.MkdirAll(filepath.Dir(state), 0700); err != nil {
		return err
	}
	cleanup := func() { _ = os.RemoveAll(filepath.Dir(state)) }
	meta, _ := json.Marshal(slotMeta{ExistingModel: g.ExistingModel})
	if err := os.WriteFile(slotMetaPath(h.dir, k), meta, 0600); err != nil {
		cleanup()
		return err
	}
	gateway, ca := main.enrollment()
	caFile := filepath.Join(filepath.Dir(state), "join-ca.crt")
	if err := os.WriteFile(caFile, []byte(ca), 0600); err != nil {
		cleanup()
		return err
	}
	joinCtx, cancel := context.WithTimeout(ctx, slotJoinTimeout)
	defer cancel()
	err := Join(joinCtx, gateway, g.Token, caFile, state)
	_ = os.Remove(caFile)
	if err != nil {
		cleanup()
		return err
	}
	if st, err := Load(state); err != nil || st.Identity.Node.ID != g.NodeID {
		cleanup()
		return errInvalidGrant
	}
	return h.start(hostCtx, SlotSpec{Index: k, ExistingModel: g.ExistingModel})
}
