package control

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"

	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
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
		if plan != nil && plan.Action != "stop" {
			return 200, map[string]any{"status": "ready", "device": machine.ID, "node_id": n.ID, "status_path": statusPath}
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
		if g.State == store.SlotFailed {
			return 409, map[string]any{"error": "slot_grant_failed", "code": g.Error, "node_id": g.NodeID}
		}
		return 202, map[string]any{"status": "waiting_for_agent", "device": machine.ID, "node_id": g.NodeID, "slot": g.Slot,
			"status_path": statusPath}
	}
	onDemand := in.OnDemand
	if onDemand == nil {
		onDemand = onDemandByDefault()
	}
	status, body := s.addSlot(ctx, devices, machine, slotRequest{Model: alias, ExistingModel: in.ExistingModel, OnDemand: onDemand,
		IdleSeconds: in.IdleSeconds})
	if out, ok := body.(map[string]any); ok && status == 202 {
		out["status"], out["device"], out["status_path"] = "waiting_for_agent", machine.ID, statusPath
	}
	return status, body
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
	type entry struct {
		Device     string `json:"device"`
		NodeID     string `json:"node_id"`
		State      string `json:"state"`
		Downloaded int64  `json:"downloaded"`
		Total      int64  `json:"total"`
		Error      string `json:"error,omitempty"`
	}
	out := []entry{}
	s.mu.Lock()
	for _, d := range devices {
		if d.Revoked || d.Node.Model != alias {
			continue
		}
		rep := s.reports[d.Node.ID]
		e := entry{Device: d.Node.ID, NodeID: d.Node.ID, State: rep.State, Downloaded: rep.Downloaded, Total: rep.Total, Error: rep.Error}
		if d.Node.DeviceID != "" {
			e.Device = d.Node.DeviceID
		}
		if e.State == "" {
			e.State = management.StateIdle
		}
		out = append(out, e)
	}
	s.mu.Unlock()
	for _, v := range grants {
		if v.Model == alias && !slices.ContainsFunc(out, func(e entry) bool { return e.NodeID == v.NodeID }) {
			e := entry{Device: v.DeviceID, NodeID: v.NodeID, State: "pending", Error: v.Error}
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
