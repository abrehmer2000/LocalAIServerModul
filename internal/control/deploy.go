package control

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
	"localaiserver/internal/store"
)

// deployRequest is the optional body of POST /admin/models/{alias}/deploy.
type deployRequest struct {
	Device      string `json:"device"`
	OnDemand    *bool  `json:"on_demand"`
	IdleSeconds int    `json:"idle_seconds"`
	// ExistingModel and Approve are needed for local models only (see slotRequest and actionRequest).
	ExistingModel string `json:"existing_model"`
	Approve       string `json:"approve_sha256"`
}

// deployModel brings an approved model onto a machine in one call: it starts the model where the machine already has
// its node, else it adds a model slot. It can be repeated: a slot that has joined since the last call is started now.
func (s *Service) deployModel(w http.ResponseWriter, r *http.Request) {
	alias := r.PathValue("alias")
	var in deployRequest
	if err := decode(w, r, &in); err != nil && !errors.Is(err, io.EOF) || !validIdle(in.IdleSeconds) || !validExistingPath(in.ExistingModel) {
		deny(w, 400)
		return
	}
	if _, ok := catalog.Lookup(alias); !ok {
		respond(w, 404, map[string]string{"error": "model_not_in_catalog"})
		return
	}
	devices, err := s.store.Devices(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	machine, ok := s.deployTarget(w, devices, in.Device)
	if !ok {
		return
	}
	status, body := s.deployOn(r.Context(), devices, machine, alias, in)
	respond(w, status, body)
}

// deployTarget picks the machine: the named one, else the only enrolled one. It has answered itself when ok is false.
func (s *Service) deployTarget(w http.ResponseWriter, devices []store.Device, id string) (config.Node, bool) {
	if id != "" {
		n := activeNode(devices, id)
		if n.ID == "" || n.DeviceID != "" {
			respond(w, 404, map[string]string{"error": "device_not_found"})
			return n, false
		}
		return n, true
	}
	var machines []config.Node
	var ids []string
	for _, d := range devices {
		if p, _ := catalog.Lookup(d.Node.Model); !d.Revoked && d.Node.DeviceID == "" && d.Node.Connection == "outbound" && !p.Embedding {
			machines, ids = append(machines, d.Node), append(ids, d.Node.ID)
		}
	}
	if len(machines) == 1 {
		return machines[0], true
	}
	code := "device_required"
	if len(machines) == 0 {
		code = "no_device"
	}
	respond(w, 409, map[string]any{"error": code, "devices": append([]string{}, ids...)})
	return config.Node{}, false
}

// deployOn starts alias on machine, or adds a slot for it when nothing there can serve it yet.
func (s *Service) deployOn(ctx context.Context, devices []store.Device, machine config.Node, alias string, in deployRequest) (int, any) {
	statusPath := "/admin/models/" + url.PathEscape(alias) + "/status"
	for _, d := range devices {
		n := d.Node
		if d.Revoked || n.Model != alias || n.ID != machine.ID && n.DeviceID != machine.ID {
			continue
		}
		plan, _ := s.store.Plan(ctx, n.ID)
		if plan != nil && plan.Action != "stop" && !s.failedUnder(n.ID, plan) {
			return 200, map[string]any{"status": "planned", "device": machine.ID, "node_id": n.ID, "status_path": statusPath}
		}
		onDemand := in.OnDemand
		if n.ID != machine.ID && onDemand == nil { // a further model loads on demand unless the operator says otherwise
			onDemand = onDemandByDefault()
		}
		idle := in.IdleSeconds
		status, body := s.applyAction(ctx, n, actionRequest{Action: "start", OnDemand: onDemand, IdleSeconds: &idle, Approve: in.Approve})
		if status == 202 {
			body = map[string]any{"status": "starting", "device": machine.ID, "node_id": n.ID, "plan": body, "status_path": statusPath}
		}
		return status, body
	}
	if g, ok := s.pendingGrant(ctx, machine.ID, alias); ok {
		return s.deployPending(ctx, g, machine.ID, statusPath, in.Approve)
	}
	onDemand := in.OnDemand
	if onDemand == nil {
		onDemand = onDemandByDefault()
	}
	status, body := s.addSlot(ctx, devices, machine, slotRequest{Model: alias, ExistingModel: in.ExistingModel, OnDemand: onDemand,
		IdleSeconds: in.IdleSeconds})
	if out, ok := body.(map[string]any); ok && status == 202 {
		// The slot starts by itself with its first heartbeat (startPending), so one call is enough.
		if s.store.PutSlotStart(ctx, out["node_id"].(string), in.Approve) != nil {
			return 503, rejected
		}
		out["status"], out["device"], out["status_path"] = "waiting_for_agent", machine.ID, statusPath
	}
	return status, body
}

// failedUnder tells whether the last report of node id is an error of the plan's own generation; an older report is no news.
func (s *Service) failedUnder(id string, plan *management.Plan) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := s.reports[id]
	return rep.State == management.StateError && rep.Generation == plan.Generation
}

// deployPending repeats a deploy whose slot has not joined yet. A failed grant is issued once more with a fresh
// enrollment; only a second failure is the operator's to see.
func (s *Service) deployPending(ctx context.Context, g store.SlotGrant, device, statusPath, approve string) (int, any) {
	if g.State == store.SlotFailed {
		fresh, ok := s.retryGrant(ctx, g)
		if !ok {
			return 409, map[string]any{"error": "slot_grant_failed", "code": g.Error, "node_id": g.NodeID}
		}
		g = fresh
	}
	if s.store.PutSlotStart(ctx, g.NodeID, approve) != nil {
		return 503, rejected
	}
	return 202, map[string]any{"status": "waiting_for_agent", "device": device, "node_id": g.NodeID, "slot": g.Slot, "status_path": statusPath}
}

// retryGrant issues the failed grant g again; ok is false when that fails too.
func (s *Service) retryGrant(ctx context.Context, g store.SlotGrant) (fresh store.SlotGrant, ok bool) {
	s.hubMu.Lock()
	defer s.hubMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	fresh, status, _ := s.reissueSlotGrant(ctx, g)
	return fresh, status == 202
}

// plansOf returns the stored plan of each node that has one.
func (s *Service) plansOf(ctx context.Context, devices []store.Device) map[string]*management.Plan {
	plans := map[string]*management.Plan{}
	for _, d := range devices {
		if p, _ := s.store.Plan(ctx, d.Node.ID); p != nil {
			plans[d.Node.ID] = p
		}
	}
	return plans
}

// currentReport is the report if it answers the node's plan; an older one is news of an earlier plan, so the agent
// has not caught up yet.
func currentReport(rep management.Report, p *management.Plan) management.Report {
	switch {
	case p == nil || rep.Generation == p.Generation:
		return rep
	case p.Action == "stop":
		return management.Report{State: management.StateIdle}
	}
	return management.Report{State: management.StateStarting}
}

// pendingGrant finds the stored slot grant for alias on machine.
func (s *Service) pendingGrant(ctx context.Context, machine, alias string) (store.SlotGrant, bool) {
	grants, _ := s.store.SlotGrants(ctx)
	for _, g := range grants {
		if g.Parent == machine && g.Model == alias {
			return g, true
		}
	}
	return store.SlotGrant{}, false
}

// stateWaiting is the status of a server that has not joined yet or has no plan yet; its model starts by itself.
const stateWaiting = "waiting_for_agent"

// startPending starts the model of a slot device that deploy added, as soon as the device has sent a heartbeat. It runs
// beside the heartbeat because resolving a catalog model may take a while; a start that cannot work yet is kept.
func (s *Service) startPending(n config.Node) {
	if n.DeviceID == "" {
		return
	}
	starts, err := s.store.SlotStarts(context.Background())
	start, ok := starts[n.ID]
	if err != nil || !ok || start.Error != "" { // a refused start waits for the operator's next deploy
		return
	}
	if _, busy := s.autoStarting.LoadOrStore(n.ID, struct{}{}); busy {
		return
	}
	go func() {
		defer s.autoStarting.Delete(n.ID)
		ctx, cancel := context.WithTimeout(event.WithContext(context.Background(), event.Event{Actor: "central:deploy"}), time.Minute)
		defer cancel()
		if plan, _ := s.store.Plan(ctx, n.ID); plan != nil { // an operator got there first
			_ = s.store.DropSlotStart(ctx, n.ID)
			return
		}
		status, body := s.applyAction(ctx, n, actionRequest{Action: "start", Approve: start.Approve})
		code := ""
		if m, ok := body.(map[string]string); ok {
			code = m["error"]
		}
		if status == 502 || status == 503 || code == "local_model_not_ready" {
			return // Hugging Face unreachable or the agent's file not measured yet: the next heartbeat tries again
		}
		if status != 202 {
			if code == "" {
				code = "start_rejected"
			}
			slog.Warn("Modell konnte nicht automatisch gestartet werden", "node", n.ID, "status", status, "error", code)
			_ = s.store.FailSlotStart(ctx, n.ID, code)
			return
		}
		_ = s.store.DropSlotStart(ctx, n.ID)
	}()
}

// pendingStarts returns the nodes whose automatic start has not produced a plan yet, with the error code of a refused one.
func (s *Service) pendingStarts(ctx context.Context, devices []store.Device) (map[string]store.SlotStart, error) {
	starts, err := s.store.SlotStarts(ctx)
	out := map[string]store.SlotStart{}
	for _, d := range devices {
		if st, ok := starts[d.Node.ID]; ok {
			if plan, _ := s.store.Plan(ctx, d.Node.ID); plan == nil {
				out[d.Node.ID] = st
			}
		}
	}
	return out, err
}

// statusEntry is one server of GET /admin/models/{alias}/status.
type statusEntry struct {
	Device     string `json:"device"`
	NodeID     string `json:"node_id"`
	State      string `json:"state"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Error      string `json:"error,omitempty"`
}

// modelStatus shows, per server that has the model, how far its provision has come.
func (s *Service) modelStatus(w http.ResponseWriter, r *http.Request) {
	alias := r.PathValue("alias")
	if _, ok := catalog.Lookup(alias); !ok {
		respond(w, 404, map[string]string{"error": "model_not_in_catalog"})
		return
	}
	devices, err := s.store.Devices(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	grants, err := s.slotGrantViews(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	pending, err := s.pendingStarts(r.Context(), devices)
	if err != nil {
		deny(w, 503)
		return
	}
	plans := s.plansOf(r.Context(), devices)
	out := []statusEntry{}
	s.mu.Lock()
	for _, d := range devices {
		if d.Revoked || d.Node.Model != alias {
			continue
		}
		rep := currentReport(s.reports[d.Node.ID], plans[d.Node.ID])
		e := statusEntry{Device: d.Node.ID, NodeID: d.Node.ID, State: rep.State, Downloaded: rep.Downloaded, Total: rep.Total, Error: rep.Error}
		if d.Node.DeviceID != "" {
			e.Device = d.Node.DeviceID
		}
		if st, ok := pending[d.Node.ID]; ok {
			e.State = stateWaiting
			if st.Error != "" {
				e.State, e.Error = management.StateError, st.Error
			}
		}
		if e.State == "" {
			e.State = management.StateIdle
		}
		out = append(out, e)
	}
	s.mu.Unlock()
	for _, v := range grants {
		if v.Model == alias && !slices.ContainsFunc(out, func(e statusEntry) bool { return e.NodeID == v.NodeID }) {
			e := statusEntry{Device: v.DeviceID, NodeID: v.NodeID, State: stateWaiting, Error: v.Error}
			if v.State == store.SlotFailed {
				e.State = management.StateError
			}
			out = append(out, e)
		}
	}
	respond(w, 200, map[string]any{"model": alias, "servers": out})
}

// onDemandByDefault is the choice for a further model when the operator made none: load it with the first request.
func onDemandByDefault() *bool {
	yes := true
	return &yes
}
