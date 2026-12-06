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
	// Planned is the memory the slot's engine took last time. It is the estimate other slots count with after a
	// restart, before this slot has planned again.
	Planned MemClaim `json:"planned"`
}

func slotMetaPath(dir string, k int) string {
	return filepath.Join(filepath.Dir(SlotStatePath(dir, k)), "slot.json")
}

func (h *SlotHost) saveMeta(k int, m slotMeta) error {
	data, _ := json.Marshal(m)
	return writeFileAtomic(slotMetaPath(h.dir, k), data, true)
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
			m := h.loadMeta(k)
			specs = append(specs, SlotSpec{Index: k, ExistingModel: m.ExistingModel, Estimate: m.Planned})
		}
	}
	return specs
}

// queueSync hands one heartbeat answer to the slot worker and returns at once. Joining a slot takes up to
// slotJoinTimeout and stopping one waits for its engine, which would hold back the main node's heartbeats past its
// lease. One worker applies the answers in order, so nothing is lost and two syncs never run at the same time.
func (h *SlotHost) queueSync(main *Runner, grants []management.SlotGrant, revoked []string) {
	h.syncMu.Lock()
	defer h.syncMu.Unlock()
	for _, g := range grants {
		// The central repeats a grant until the slot has joined; the same device is applied only once.
		if !h.syncPending[g.NodeID] {
			h.syncPending[g.NodeID] = true
			h.syncQueue = append(h.syncQueue, syncItem{grant: g})
		}
	}
	for _, id := range revoked {
		h.syncQueue = append(h.syncQueue, syncItem{revoked: id})
	}
	if !h.syncing && len(h.syncQueue) > 0 {
		h.syncing = true
		go h.syncWorker(main)
	}
}

type syncItem struct {
	grant   management.SlotGrant
	revoked string // node id to drop; "" = apply grant
}

func (h *SlotHost) syncWorker(main *Runner) {
	for {
		h.syncMu.Lock()
		if len(h.syncQueue) == 0 {
			h.syncing = false
			h.syncMu.Unlock()
			return
		}
		it := h.syncQueue[0]
		h.syncQueue = h.syncQueue[1:]
		h.syncMu.Unlock()
		if it.revoked != "" {
			h.dropSlot(it.revoked)
			continue
		}
		g := it.grant
		if err := h.add(h.hostContext(), main, g); err != nil {
			slog.Warn("model slot not started", "slot", g.Slot, "node_id", g.NodeID, "error", err)
		}
		h.syncMu.Lock()
		delete(h.syncPending, g.NodeID)
		h.syncMu.Unlock()
	}
}

func (h *SlotHost) hostContext() context.Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ctx
}

// rememberPlanned stores what granted slot k took, so that after a restart the other slots count with it at once.
func (h *SlotHost) rememberPlanned(k int, c MemClaim) {
	if k < 2 {
		return
	}
	if m := h.loadMeta(k); m.Planned != c {
		m.Planned = c
		_ = h.saveMeta(k, m) // best effort: without it the slot just starts without an estimate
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
	state := SlotStatePath(h.dir, k)
	if err := os.MkdirAll(filepath.Dir(state), 0700); err != nil {
		return err
	}
	cleanup := func() { _ = os.RemoveAll(filepath.Dir(state)) }
	if err := h.saveMeta(k, slotMeta{ExistingModel: g.ExistingModel}); err != nil {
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
	return h.start(ctx, SlotSpec{Index: k, ExistingModel: g.ExistingModel})
}
