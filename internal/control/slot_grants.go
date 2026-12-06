package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"path"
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

type slotGrant struct {
	management.SlotGrant
	expires time.Time
}

// slotRevokedTTL bounds how stale the list of revoked slot devices in a heartbeat answer may be.
const slotRevokedTTL = 5 * time.Second

// addSlotModel adds a further chat model to an enrolled machine: it prepares the enrollment of a new node for the
// next free slot and keeps it for the machine's own next heartbeat. Nothing reaches the machine by any other way.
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
	if parent.Connection != "outbound" || parent.DeviceID != "" {
		respond(w, 409, map[string]string{"error": "outbound_agent_required"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.freeSlot(devices, parent.ID)
	if slot == 0 {
		respond(w, 409, map[string]string{"error": "no_free_slot"})
		return
	}
	var suffix [3]byte
	_, _ = rand.Read(suffix[:])
	id := fmt.Sprintf("%s-m%d-%s", parent.ID[:min(len(parent.ID), 100)], slot, hex.EncodeToString(suffix[:]))
	n := config.Node{
		ID: id, URL: "https://agent.invalid", Model: in.Model, UpstreamModel: in.Model, Revision: defaultRevision,
		Capacity: 1, Connection: "outbound", DeviceID: parent.ID, Slot: slot,
	}
	if config.ValidateNode(n) != nil {
		deny(w, 400)
		return
	}
	if s.pool.CheckDescriptor(n) != nil {
		respond(w, 409, map[string]string{"error": "node_or_revision_conflict"})
		return
	}
	token := randomID("jt_")
	expires := time.Now().Add(slotGrantTTL)
	if s.store.IssueJoin(r.Context(), TokenHash(token), n, expires, event.FromContext(r.Context()).Actor) != nil {
		respond(w, 409, map[string]string{"error": "enrollment_not_created"})
		return
	}
	if s.slotGrants == nil {
		s.slotGrants = map[string][]slotGrant{}
	}
	g := management.SlotGrant{Slot: slot, NodeID: id, Token: token, ExistingModel: in.ExistingModel}
	s.slotGrants[parent.ID] = append(s.slotGrants[parent.ID], slotGrant{g, expires})
	respond(w, 202, map[string]any{"node_id": id, "device_id": parent.ID, "slot": slot, "model": in.Model, "state": "pending"})
}

type slotRequest struct {
	Model         string `json:"model"`
	ExistingModel string `json:"existing_model"`
}

// readSlotRequest decodes and checks the request; it has answered the caller itself when ok is false.
func readSlotRequest(w http.ResponseWriter, r *http.Request) (in slotRequest, ok bool) {
	if decode(w, r, &in) != nil || !validExistingPath(in.ExistingModel) {
		deny(w, 400)
		return in, false
	}
	p, found := catalog.Lookup(in.Model)
	code := ""
	switch {
	case !found:
		code = "model_not_in_catalog"
	case p.Local && in.ExistingModel == "":
		code = "existing_model_required"
	case !p.Local && in.ExistingModel != "":
		code = "existing_model_only_for_local_models"
	}
	if code != "" {
		respond(w, 400, map[string]string{"error": code})
	}
	return in, code == ""
}

// validExistingPath bounds the machine-local file path; the agent checks that it is a usable GGUF.
func validExistingPath(p string) bool {
	if p == "" {
		return true
	}
	return len(p) <= maxExistingModelPath && absoluteAnyOS(p) && strings.EqualFold(path.Ext(strings.ReplaceAll(p, `\`, "/")), ".gguf") &&
		!strings.ContainsFunc(p, func(c rune) bool { return c < ' ' || c == 0x7f })
}

// freeSlot returns the lowest granted slot of the machine that no active slot device and no pending grant uses, or 0.
// s.mu must be held.
func (s *Service) freeSlot(devices []store.Device, parent string) int {
	used := map[int]bool{}
	for _, d := range devices {
		if d.Node.DeviceID == parent && !d.Revoked {
			used[d.Node.Slot] = true
		}
	}
	for _, g := range s.slotGrants[parent] {
		used[g.Slot] = true
	}
	for k := firstGrantedSlot; k < management.MaxModelSlots; k++ {
		if !used[k] {
			return k
		}
	}
	return 0
}

// takeSlotGrants hands over the unexpired grants of the authenticated device exactly once. s.mu must be held.
func (s *Service) takeSlotGrants(parent string) []management.SlotGrant {
	var out []management.SlotGrant
	for _, g := range s.slotGrants[parent] {
		if time.Now().Before(g.expires) {
			out = append(out, g.SlotGrant)
		}
	}
	delete(s.slotGrants, parent)
	return out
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
	return s.revokedByParent[parent]
}

// revokeSlotsOf revokes the slot devices of a machine whose main device was revoked. s.mu must be held.
func (s *Service) revokeSlotsOf(ctx context.Context, devices []store.Device, parent, actor string) {
	delete(s.slotGrants, parent)
	for _, d := range devices {
		if d.Node.DeviceID == parent && !d.Revoked && s.store.Revoke(ctx, d.Node.ID, actor) == nil {
			s.rev.markRevoked(d.Node.ID)
			s.broker.CancelNode(d.Node.ID)
			s.pool.Heartbeat(d.Node.ID, false, 0)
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
