package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
	"localaiserver/internal/store"
)

// slotGrantTTL is how long an enrollment for a further model stays valid: the machine may be offline for a while.
const slotGrantTTL = time.Hour

// firstGrantedSlot is the lowest slot the central hands out; 0 is the main model, 1 the embedding companion.
const firstGrantedSlot = 2

const maxExistingModelPath = 1024

// slotRevokedTTL bounds how stale the list of revoked slot devices in a heartbeat answer may be.
const slotRevokedTTL = 5 * time.Second

// slotHostError names why a machine cannot take further models ("" = it can). s.mu must be held for the report.
func (s *Service) slotHostError(parent config.Node) string {
	p, _ := catalog.Lookup(parent.Model)
	switch {
	case parent.Connection != "outbound" || parent.DeviceID != "" || p.Embedding:
		return "outbound_agent_required" // direct mode, a slot device or the embedding companion
	case !s.reports[parent.ID].SlotGrants:
		return "agent_update_required" // the agent is too old to apply and acknowledge grants (or has not reported yet)
	}
	return ""
}

// addSlotModel adds a further chat model to an enrolled machine: it prepares the enrollment of a new node for the
// next free slot and keeps it in the store until the machine's agent acknowledges it with a heartbeat.
func (s *Service) addSlotModel(w http.ResponseWriter, r *http.Request) {
	in, ok := readSlotRequest(w, r)
	if !ok {
		return
	}
	devices, err := s.store.Devices(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	parent := activeNode(devices, r.PathValue("id"))
	if parent.ID == "" {
		deny(w, 404)
		return
	}
	status, body := s.addSlot(r.Context(), devices, parent, in)
	respond(w, status, body)
}

// addSlot issues the grant for the next free slot of parent; the dashboard's add form and deploy both end here.
func (s *Service) addSlot(ctx context.Context, devices []store.Device, parent config.Node, in slotRequest) (int, any) {
	// A library model must not be removed between this check and the stored grant (hubRemove looks at the grants).
	s.hubMu.Lock()
	defer s.hubMu.Unlock()
	if code := slotModelError(in); code != "" {
		return 400, map[string]string{"error": code}
	}
	p, _ := catalog.Lookup(in.Model)
	s.mu.Lock()
	defer s.mu.Unlock()
	if code := s.slotHostError(parent); code != "" {
		return 409, map[string]string{"error": code}
	}
	if p.Source == catalog.HubSource && s.reports[parent.ID].NoHubModels {
		return 409, map[string]string{"error": "hub_models_disabled"}
	}
	slot, err := s.freeSlot(ctx, devices, parent.ID)
	if err != nil {
		return 503, rejected
	}
	if slot == 0 {
		return 409, map[string]string{"error": "no_free_slot"}
	}
	g, code := s.issueSlotGrant(ctx, parent, slot, in)
	if code != "" {
		return 409, map[string]string{"error": code}
	}
	out := map[string]any{"node_id": g.NodeID, "device_id": parent.ID, "slot": slot, "model": in.Model, "state": "pending"}
	if in.OnDemand != nil { // stored for the slot's first plan; without a choice the default of that start applies
		d := store.NodeDemand{OnDemand: *in.OnDemand, IdleSeconds: in.IdleSeconds}
		if s.store.PutNodeDemand(ctx, g.NodeID, d) != nil {
			s.discardGrant(ctx, devices, g, event.FromContext(ctx).Actor)
			return 503, rejected
		}
		out["on_demand"], out["idle_seconds"] = d.OnDemand, d.IdleSeconds
	}
	return 202, out
}

// issueSlotGrant creates the join token and the stored grant for slot of parent; code is "" on success.
// s.mu must be held.
func (s *Service) issueSlotGrant(ctx context.Context, parent config.Node, slot int, in slotRequest) (g store.SlotGrant, code string) {
	var suffix [3]byte
	_, _ = rand.Read(suffix[:])
	id := fmt.Sprintf("%s-m%d-%s", parent.ID[:min(len(parent.ID), 100)], slot, hex.EncodeToString(suffix[:]))
	n := config.Node{
		ID: id, URL: "https://agent.invalid", Model: in.Model, UpstreamModel: in.Model, Revision: defaultRevision,
		Capacity: 1, Connection: "outbound", DeviceID: parent.ID, Slot: slot,
	}
	if config.ValidateNode(n) != nil || s.pool.CheckDescriptor(n) != nil {
		return g, "node_or_revision_conflict"
	}
	token := randomID("jt_")
	now := time.Now()
	g = store.SlotGrant{NodeID: id, Parent: parent.ID, Slot: slot, Model: in.Model, ExistingModel: in.ExistingModel, Token: token,
		TokenHash: TokenHash(token), State: store.SlotPending, Issued: now, Expires: now.Add(slotGrantTTL)}
	if s.store.IssueJoin(ctx, g.TokenHash, n, g.Expires, event.FromContext(ctx).Actor) != nil || s.store.PutSlotGrant(ctx, g) != nil {
		return g, "enrollment_not_created"
	}
	return g, ""
}

type slotRequest struct {
	Model         string `json:"model"`
	ExistingModel string `json:"existing_model"`
	// OnDemand and IdleSeconds are the choice for the slot's start; the dashboard sends it with that start.
	OnDemand    *bool `json:"on_demand"`
	IdleSeconds int   `json:"idle_seconds"`
}

// readSlotRequest decodes and checks the request; it has answered the caller itself when ok is false.
func readSlotRequest(w http.ResponseWriter, r *http.Request) (in slotRequest, ok bool) {
	if decode(w, r, &in) != nil || !validExistingPath(in.ExistingModel) || !validIdle(in.IdleSeconds) {
		deny(w, 400)
		return in, false
	}
	if code := slotModelError(in); code != "" {
		respond(w, 400, map[string]string{"error": code})
		return in, false
	}
	return in, true
}

// slotModelError names why the model of the request cannot be a slot ("" = it can).
func slotModelError(in slotRequest) string {
	p, found := catalog.Lookup(in.Model)
	switch {
	case !found:
		return "model_not_in_catalog"
	case p.Local && in.ExistingModel == "":
		return "existing_model_required"
	case !p.Local && in.ExistingModel != "":
		return "existing_model_only_for_local_models"
	}
	return ""
}

// validExistingPath bounds the machine-local file path; the agent checks that it is a usable GGUF.
func validExistingPath(p string) bool {
	if p == "" {
		return true
	}
	return len(p) <= maxExistingModelPath && absoluteAnyOS(p) && strings.EqualFold(path.Ext(strings.ReplaceAll(p, `\`, "/")), ".gguf") &&
		!strings.ContainsFunc(p, func(c rune) bool { return c < ' ' || c == 0x7f })
}

// freeSlot returns the lowest granted slot of the machine that no active slot device and no stored grant (pending or
// failed, until discarded) uses, or 0. s.mu must be held.
func (s *Service) freeSlot(ctx context.Context, devices []store.Device, parent string) (int, error) {
	used := map[int]bool{}
	for _, d := range devices {
		if d.Node.DeviceID == parent && !d.Revoked {
			used[d.Node.Slot] = true
		}
	}
	grants, err := s.store.SlotGrants(ctx)
	if err != nil {
		return 0, err
	}
	for _, g := range grants {
		if g.Parent == parent {
			used[g.Slot] = true
		}
	}
	for k := firstGrantedSlot; k < management.MaxModelSlots; k++ {
		if !used[k] {
			return k, nil
		}
	}
	return 0, nil
}

// pendingSlotGrants returns the unexpired grants of the authenticated device that are not acknowledged yet. They stay
// stored, so the same grants come with every heartbeat until the agent acknowledges them. s.mu must be held.
func (s *Service) pendingSlotGrants(ctx context.Context, parent string) []management.SlotGrant {
	grants, err := s.store.SlotGrants(ctx)
	if err != nil {
		return nil // repeated with the next heartbeat
	}
	var out []management.SlotGrant
	for _, g := range grants {
		if g.Parent == parent && g.State == store.SlotPending && time.Now().Before(g.Expires) {
			out = append(out, management.SlotGrant{Slot: g.Slot, NodeID: g.NodeID, Token: g.Token, ExistingModel: g.ExistingModel})
		}
	}
	return out
}

// applySlotAcks ends the grants the agent reports on: success removes them, a failure keeps them visible.
// Acknowledgements for grants of another machine are ignored. s.mu must be held.
func (s *Service) applySlotAcks(ctx context.Context, parent string, acks []management.SlotAck) {
	if len(acks) == 0 {
		return
	}
	grants, err := s.store.SlotGrants(ctx)
	if err != nil {
		return // the agent repeats the acknowledgement while the grant keeps coming
	}
	for _, g := range grants {
		for _, a := range acks {
			if a.NodeID != g.NodeID || g.Parent != parent {
				continue
			}
			switch {
			case a.OK:
				_ = s.store.DropSlotGrant(ctx, g.NodeID)
			case management.ValidSlotError(a.ErrorCode):
				_ = s.store.FailSlotGrant(ctx, g.NodeID, a.ErrorCode)
			default:
				_ = s.store.FailSlotGrant(ctx, g.NodeID, management.SlotErrorUndefined)
			}
		}
	}
}

// slotGrantView is one grant as the overview shows it; the token never leaves the central.
type slotGrantView struct {
	NodeID   string `json:"node_id"`
	DeviceID string `json:"device_id"`
	Slot     int    `json:"slot"`
	Model    string `json:"model"`
	State    string `json:"state"` // pending | failed
	Error    string `json:"error,omitempty"`
	IssuedAt int64  `json:"issued_at"`
}

func (s *Service) slotGrantViews(ctx context.Context) ([]slotGrantView, error) {
	grants, err := s.store.SlotGrants(ctx)
	out := make([]slotGrantView, 0, len(grants))
	for _, g := range grants {
		v := slotGrantView{NodeID: g.NodeID, DeviceID: g.Parent, Slot: g.Slot, Model: g.Model, State: g.State, Error: g.Error,
			IssuedAt: g.Issued.Unix()}
		if g.State == store.SlotPending && !time.Now().Before(g.Expires) {
			v.State, v.Error = store.SlotFailed, management.SlotErrorExpired
		}
		out = append(out, v)
	}
	return out, err
}

// retrySlotGrant issues the grant again for the same slot and model; the old token and device stop working.
func (s *Service) retrySlotGrant(w http.ResponseWriter, r *http.Request) {
	s.hubMu.Lock() // the model must still exist when the grant is issued again (see addSlot)
	defer s.hubMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.findSlotGrant(r.Context(), r.PathValue("id"))
	if !ok {
		deny(w, 404)
		return
	}
	_, status, body := s.reissueSlotGrant(r.Context(), g)
	respond(w, status, body)
}

// reissueSlotGrant replaces grant g by a new one for the same slot and model and answers like the retry endpoint.
// hubMu and s.mu must be held.
func (s *Service) reissueSlotGrant(ctx context.Context, g store.SlotGrant) (fresh store.SlotGrant, status int, body any) {
	if _, found := catalog.Lookup(g.Model); !found {
		return fresh, 409, map[string]string{"error": "model_not_in_catalog"}
	}
	devices, err := s.store.Devices(ctx)
	if err != nil {
		return fresh, 503, rejected
	}
	parent := activeNode(devices, g.Parent)
	if parent.ID == "" {
		return fresh, 404, rejected
	}
	if code := s.slotHostError(parent); code != "" {
		return fresh, 409, map[string]string{"error": code}
	}
	demands, _ := s.store.NodeDemands(ctx)
	starts, _ := s.store.SlotStarts(ctx)
	s.discardGrant(ctx, devices, g, event.FromContext(ctx).Actor)
	fresh, code := s.issueSlotGrant(ctx, parent, g.Slot, slotRequest{Model: g.Model, ExistingModel: g.ExistingModel})
	if code != "" {
		return fresh, 409, map[string]string{"error": code}
	}
	if d, ok := demands[g.NodeID]; ok { // the choice belongs to the slot, not to the old enrollment
		_ = s.store.PutNodeDemand(ctx, fresh.NodeID, d)
	}
	if st, ok := starts[g.NodeID]; ok {
		_ = s.store.PutSlotStart(ctx, fresh.NodeID, st.Approve)
	}
	return fresh, 202, map[string]any{"node_id": fresh.NodeID, "device_id": parent.ID, "slot": g.Slot, "model": g.Model, "state": "pending"}
}

// discardSlotGrant forgets a grant for good; its token and a device it may have enrolled stop working.
func (s *Service) discardSlotGrant(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.findSlotGrant(r.Context(), r.PathValue("id"))
	if !ok {
		deny(w, 404)
		return
	}
	devices, err := s.store.Devices(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	s.discardGrant(r.Context(), devices, g, event.FromContext(r.Context()).Actor)
	respond(w, 200, map[string]bool{"discarded": true})
}

func (s *Service) findSlotGrant(ctx context.Context, id string) (store.SlotGrant, bool) {
	grants, _ := s.store.SlotGrants(ctx)
	for _, g := range grants {
		if g.NodeID == id {
			return g, true
		}
	}
	return store.SlotGrant{}, false
}

// discardGrant revokes the join token and the slot device the grant may already have enrolled. s.mu must be held.
func (s *Service) discardGrant(ctx context.Context, devices []store.Device, g store.SlotGrant, actor string) {
	_ = s.store.DropSlotGrant(ctx, g.NodeID)
	_ = s.store.DropNodeDemand(ctx, g.NodeID)
	_ = s.store.DropSlotStart(ctx, g.NodeID)
	for _, d := range devices {
		if d.Node.ID == g.NodeID && !d.Revoked {
			s.revokeNode(ctx, d.Node.ID, actor)
			s.revokedAt = time.Time{} // the agent stops the slot with its next heartbeat
		}
	}
}

// revokeNode revokes one device and cuts it off at once. s.mu must be held.
func (s *Service) revokeNode(ctx context.Context, id, actor string) {
	if s.store.Revoke(ctx, id, actor) == nil {
		_ = s.store.DropNodeDemand(ctx, id) // a revoked device never loads again, its stored choice is dead weight
		_ = s.store.DropSlotStart(ctx, id)
		s.rev.markRevoked(id)
		s.broker.CancelNode(id)
		s.pool.Heartbeat(id, false, 0)
	}
}

// revokedSlots lists the revoked slot devices of a machine so its agent can stop them. s.mu must be held.
func (s *Service) revokedSlots(ctx context.Context, parent string) []string {
	if time.Since(s.revokedAt) > slotRevokedTTL {
		devices, err := s.store.Devices(ctx)
		if err != nil {
			return nil // the list is repeated with every heartbeat
		}
		s.revokedByParent = map[string][]string{}
		for _, d := range devices {
			if d.Revoked && d.Node.DeviceID != "" {
				s.revokedByParent[d.Node.DeviceID] = append(s.revokedByParent[d.Node.DeviceID], d.Node.ID)
			}
		}
		s.revokedAt = time.Now()
	}
	var out []string
	for _, id := range s.revokedByParent[parent] {
		if !s.droppedSlots[id] {
			out = append(out, id)
		}
	}
	return out
}

// applyDroppedSlots remembers which revoked slot devices the agent has stopped, so they are not listed again.
// Only ids of the machine's own revoked slots count. s.mu must be held.
func (s *Service) applyDroppedSlots(ctx context.Context, parent string, dropped []string) {
	if len(dropped) == 0 {
		return
	}
	s.revokedSlots(ctx, parent) // refresh the lists
	if s.droppedSlots == nil {
		s.droppedSlots = map[string]bool{}
	}
	for _, id := range dropped {
		if slices.Contains(s.revokedByParent[parent], id) {
			s.droppedSlots[id] = true
		}
	}
}

// revokeSlotsOf revokes the slot devices of a machine whose main device was revoked. s.mu must be held.
func (s *Service) revokeSlotsOf(ctx context.Context, devices []store.Device, parent, actor string) {
	if grants, err := s.store.SlotGrants(ctx); err == nil {
		for _, g := range grants {
			if g.Parent == parent {
				_ = s.store.DropSlotGrant(ctx, g.NodeID)
			}
		}
	}
	for _, d := range devices {
		if d.Node.DeviceID == parent && !d.Revoked {
			s.revokeNode(ctx, d.Node.ID, actor)
		}
	}
}

// absoluteAnyOS accepts a Unix path or a Windows drive/UNC path; the central cannot know the agent's OS.
func absoluteAnyOS(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) > 2 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z')
}
