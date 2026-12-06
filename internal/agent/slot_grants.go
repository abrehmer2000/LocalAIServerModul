package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"localaiserver/internal/management"
)

const slotJoinTimeout = 20 * time.Second

var (
	errInvalidGrant = errors.New(management.SlotErrorInvalid)
	errJoinFailed   = errors.New(management.SlotErrorJoin)
	errStartFailed  = errors.New(management.SlotErrorStart)
)

// slotErrorCode maps what addSlot returned to the fixed code the central shows; raw errors stay in the agent's log.
func slotErrorCode(err error) string {
	switch {
	case errors.Is(err, errInvalidGrant):
		return management.SlotErrorInvalid
	case errors.Is(err, errJoinFailed):
		return management.SlotErrorJoin
	case errors.Is(err, errStartFailed):
		return management.SlotErrorStart
	}
	return management.SlotErrorUndefined
}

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

// SavedEstimate is the memory slot k took last time (zero when unknown), to be registered at startup.
func (h *SlotHost) SavedEstimate(k int) MemClaim { return h.loadMeta(k).Planned }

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
	// Revocations first: a re-issued grant takes the slot of the one it replaces.
	for _, id := range revoked {
		if _, seen := h.revoked[id]; !seen { // listed until the central has our confirmation: drop each device once
			h.revoked[id] = false
			h.syncQueue = append(h.syncQueue, syncItem{revoked: id})
		}
	}
	for _, g := range grants {
		// The central repeats a grant until it is acknowledged; the same device is applied only once.
		if !h.syncPending[g.NodeID] {
			h.syncPending[g.NodeID] = true
			h.syncQueue = append(h.syncQueue, syncItem{grant: g})
		}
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
			h.syncMu.Lock()
			h.revoked[it.revoked] = true
			h.syncMu.Unlock()
			continue
		}
		g := it.grant
		ack := management.SlotAck{NodeID: g.NodeID, OK: true}
		// A grant applied before whose confirmation got lost is confirmed again without joining twice.
		if !h.joined(g.NodeID) {
			if err := h.add(h.hostContext(), main, g); err != nil {
				slog.Warn("model slot not started", "slot", g.Slot, "node_id", g.NodeID, "error", err)
				ack = management.SlotAck{NodeID: g.NodeID, ErrorCode: slotErrorCode(err)}
			}
		}
		h.syncMu.Lock()
		h.acks[g.NodeID] = ack
		delete(h.syncPending, g.NodeID)
		h.syncMu.Unlock()
	}
}

// joined reports whether a slot of this machine is enrolled as node id.
func (h *SlotHost) joined(id string) bool {
	for k := 2; k < MaxSlots; k++ {
		if st, err := Load(SlotStatePath(h.dir, k)); err == nil && st.Identity.Node.ID == id {
			return true
		}
	}
	return false
}

// slotAcks returns the grant outcomes and dropped slot devices the central has not confirmed yet; they go with every
// heartbeat until then.
func (h *SlotHost) slotAcks() (acks []management.SlotAck, dropped []string) {
	h.syncMu.Lock()
	defer h.syncMu.Unlock()
	for _, a := range h.acks {
		acks = append(acks, a)
	}
	for id, done := range h.revoked {
		if done {
			dropped = append(dropped, id)
		}
	}
	return acks, dropped
}

// slotAcked forgets the outcomes the central has received (the heartbeat that carried them was answered).
func (h *SlotHost) slotAcked(sent []management.SlotAck, dropped []string) {
	h.syncMu.Lock()
	defer h.syncMu.Unlock()
	for _, id := range dropped {
		delete(h.revoked, id)
	}
	for _, a := range sent {
		if h.acks[a.NodeID] == a {
			delete(h.acks, a.NodeID)
		}
	}
}

func (h *SlotHost) hostContext() context.Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ctx
}

// rememberPlanned stores what slot k took, so that after a restart the other slots count with it at once.
func (h *SlotHost) rememberPlanned(k int, c MemClaim) {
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
		h.pruneModels() // frees the removed slot's models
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
	gateway, ca, pair := main.enrollment()
	caFile := filepath.Join(filepath.Dir(state), "join-ca.crt")
	if err := os.WriteFile(caFile, []byte(ca), 0600); err != nil {
		cleanup()
		return err
	}
	joinCtx, cancel := context.WithTimeout(ctx, slotJoinTimeout)
	defer cancel()
	err := JoinWithCertificate(joinCtx, gateway, g.Token, caFile, state, &pair)
	_ = os.Remove(caFile)
	if err != nil {
		cleanup()
		return fmt.Errorf("%w: %v", errJoinFailed, err)
	}
	if st, err := Load(state); err != nil || st.Identity.Node.ID != g.NodeID {
		cleanup()
		return errInvalidGrant
	}
	if err := h.start(ctx, SlotSpec{Index: k, ExistingModel: g.ExistingModel}); err != nil {
		return fmt.Errorf("%w: %v", errStartFailed, err)
	}
	return nil
}
