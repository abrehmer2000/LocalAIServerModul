package control

import (
	"context"
	"localaiserver/internal/config"
	"localaiserver/internal/management"
	"localaiserver/internal/pool"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"localaiserver/internal/store"
)

// heartbeat holds s.mu across the store writes so one node's audit events keep report order.
func (s *Service) heartbeat(w http.ResponseWriter, r *http.Request) {
	if n, ok := s.heartbeatLocked(w, r); ok {
		s.startPending(n) // after the lock: starting a model takes other locks and may reach Hugging Face
	}
}

func (s *Service) heartbeatLocked(w http.ResponseWriter, r *http.Request) (config.Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, _, err := s.authenticate(r)
	if err != nil {
		deny(w, 401)
		return n, false
	}
	var h management.Heartbeat
	if err = decodeAgent(w, r, &h); err != nil {
		deny(w, 400)
		return n, false
	}
	s.applySlotAcks(r.Context(), n.ID, h.SlotAcks)
	s.applyDroppedSlots(r.Context(), n.ID, h.DroppedSlots)
	if h.Report != nil {
		if status := s.applyReport(r.Context(), n, h.Report); status != 0 {
			deny(w, status)
			return n, false
		}
	}
	if !s.applyReadiness(r.Context(), n, h.Ready) {
		deny(w, 503)
		return n, false
	}
	s.respondPlan(w, r, n)
	return n, true
}

// applyReport validates and stores a report and returns 0, or the HTTP status to reject with.
func (s *Service) applyReport(ctx context.Context, n config.Node, rep *management.Report) int {
	s.normalizeReport(n.ID, rep)
	if !validReport(*rep) {
		return 400
	}
	rep.ReceivedAt = time.Now().UnixMilli()
	old := s.reports[n.ID]
	if old.State != rep.State || old.Generation != rep.Generation || old.Error != rep.Error {
		e := store.Event{Type: "model.state_changed", NodeID: n.ID, Actor: "device:" + n.ID, Outcome: rep.State, Revision: rep.Generation}
		if s.store.Append(ctx, e) != nil {
			return 503
		}
	}
	s.reports[n.ID] = *rep
	// A restarting engine reports no vision; forget the capability only when a running engine lacks it.
	if rep.Vision || rep.State == management.StateRunning {
		s.pool.SetVision(n.ID, rep.Vision)
	}
	s.pool.SetEngine(n.ID, engineOf(rep))
	if rep.State == management.StateRunning && rep.Slots > 0 && !s.applyCapacity(ctx, n.ID, rep) {
		return 503
	}
	return 0
}

// engineOf is what /api/ps shows of a report; the VRAM share follows the GPU layers the engine reported.
func engineOf(rep *management.Report) pool.Engine {
	if rep.State != management.StateRunning {
		return pool.Engine{}
	}
	e := pool.Engine{Running: true, Size: rep.Total, UnloadAt: rep.UnloadAt}
	if rep.TotalLayers > 0 && rep.GPULayers > 0 {
		e.SizeVRAM = rep.Total / int64(rep.TotalLayers) * int64(min(rep.GPULayers, rep.TotalLayers))
	}
	return e
}

// applyCapacity applies the measured engine profile and reports false if the audit write failed.
func (s *Service) applyCapacity(ctx context.Context, id string, rep *management.Report) bool {
	old, now, ok := s.pool.SetCapacity(id, rep.Slots, rep.CtxPerSlot)
	if ok {
		s.broker.SetCapacity(id, now)
	}
	if !ok || old == now {
		return true
	}
	slog.Info("node capacity changed", "node", id, "old_slots", old, "new_slots", now)
	e := store.Event{Type: "node.capacity_changed", NodeID: id, Actor: "device:" + id, Outcome: "slots=" + strconv.Itoa(now)}
	return s.store.Append(ctx, e) == nil
}

// applyReadiness records readiness changes and the lease; it reports false if the audit write failed.
func (s *Service) applyReadiness(ctx context.Context, n config.Node, ready bool) bool {
	if n.Connection == "outbound" {
		ready = ready && s.broker.Online(n.ID)
	}
	previous, known := s.states[n.ID]
	if !known || previous != ready {
		outcome := "unready"
		if ready {
			outcome = "ready"
		}
		e := store.Event{Type: "node.readiness_changed", NodeID: n.ID, Actor: "device:" + n.ID, Outcome: outcome}
		if s.store.Append(ctx, e) != nil {
			return false
		}
		s.states[n.ID] = ready
	}
	s.seen[n.ID] = time.Now()
	s.pool.Heartbeat(n.ID, ready, Lease)
	return true
}

func (s *Service) respondPlan(w http.ResponseWriter, r *http.Request, n config.Node) {
	plan, _ := s.store.Plan(r.Context(), n.ID)
	respond(w, 200, management.HeartbeatResponse{
		Lease: int(Lease / time.Second), Plan: plan, Capacity: n.Capacity,
		SlotGrants: s.pendingSlotGrants(r.Context(), n.ID), RevokedSlots: s.revokedSlots(r.Context(), n.ID),
	})
}

// normalizeReport maps codes this gateway does not know (from a newer agent) to fixed values;
// all size and range bounds stay strict in validReport.
func (s *Service) normalizeReport(id string, rep *management.Report) {
	unknown := 0
	if !management.ValidState(rep.State) {
		unknown = len(rep.State)
		rep.State = stateUnknown
	}
	if !management.ValidError(rep.Error) {
		unknown = len(rep.Error)
		rep.Error = errorUnknown
	}
	if !management.ValidBackend(rep.Backend) {
		rep.Backend = ""
	}
	// Informational only: a bad value must not make the whole heartbeat (and the node's readiness) fail.
	if len(rep.AgentVersion) > maxAgentVersion || !validVersionText(rep.AgentVersion, "+") {
		rep.AgentVersion = ""
	}
	if unknown > 0 && !s.warned[id] {
		s.warned[id] = true
		slog.Warn("agent report has unknown code", "node", id, "code_length", unknown)
	}
}
