package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"localaiserver/internal/buildinfo"

	"localaiserver/internal/catalog"
	"localaiserver/internal/config"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
	"localaiserver/internal/store"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Bundle contains a short-lived enrollment secret, never an API key or CA private key.
type Bundle struct {
	Version int    `json:"version"`
	Gateway string `json:"gateway"`
	CA      string `json:"ca"`
	Token   string `json:"token"`
	Expires string `json:"expires_at"`
	NodeID  string `json:"node_id"`
}

func randomID(prefix string) string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b[:])
}

// AdminHandler must be wrapped in gateway.Admin; it never authenticates ordinary API keys itself.
func (s *Service) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	s.adminRoutes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if event.FromContext(r.Context()).Actor == "" {
			deny(w, 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Service) overview(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.Devices(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	type device struct {
		ID         string            `json:"id"`
		Model      string            `json:"model"`
		Revision   string            `json:"revision"`
		Connection string            `json:"connection"`
		Capacity   int               `json:"capacity"`
		Revoked    bool              `json:"revoked"`
		DeviceID   string            `json:"device_id,omitempty"` // main device of the machine this model slot runs on
		Slot       int               `json:"slot,omitempty"`
		CanAddSlot bool              `json:"can_add_model"` // false: a slot device, the embedding companion or an agent too old
		Report     management.Report `json:"report"`
		Plan       *management.Plan  `json:"plan,omitempty"`
		Demand     *store.NodeDemand `json:"demand,omitempty"` // stored choice of a node without plan
	}
	out := make([]device, 0, len(devices))
	s.mu.Lock()
	reports := make(map[string]management.Report, len(s.reports))
	for k, v := range s.reports {
		reports[k] = v
	}
	canAdd := make(map[string]bool, len(devices))
	for _, d := range devices {
		canAdd[d.Node.ID] = !d.Revoked && s.slotHostError(d.Node) == ""
	}
	s.mu.Unlock()
	grants, err := s.slotGrantViews(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	demands, _ := s.store.NodeDemands(r.Context())
	for _, d := range devices {
		p, _ := s.store.Plan(r.Context(), d.Node.ID)
		out = append(
			out,
			device{
				ID:         d.Node.ID,
				Model:      d.Node.Model,
				Revision:   d.Node.Revision,
				Connection: d.Node.Connection,
				Capacity:   d.Node.Capacity,
				Revoked:    d.Revoked,
				DeviceID:   d.Node.DeviceID,
				Slot:       d.Node.Slot,
				CanAddSlot: canAdd[d.Node.ID],
				Report:     reports[d.Node.ID],
				Plan:       p,
				Demand:     storedDemand(demands, d.Node.ID, p),
			},
		)
	}
	if !s.auditOverview(r) {
		deny(w, 503)
		return
	}
	respond(w, 200, map[string]any{"devices": out, "slot_grants": grants, "nodes": s.pool.Snapshot(), "catalog": catalog.List(),
		"central_version": buildinfo.Version})
}

// storedDemand is the choice stored for a node that has no plan yet, else nil.
func storedDemand(demands map[string]store.NodeDemand, id string, plan *management.Plan) *store.NodeDemand {
	if d, ok := demands[id]; ok && plan == nil {
		return &d
	}
	return nil
}

// overviewAuditInterval bounds audit noise: dashboards poll the overview every few seconds.
const overviewAuditInterval = time.Minute

// auditOverview records the first overview read per key and minute; false means the audit store failed.
func (s *Service) auditOverview(r *http.Request) bool {
	e := event.FromContext(r.Context())
	now := time.Now()
	if last, ok := s.overviewAt.Load(e.KeyID); ok && now.Sub(last.(time.Time)) < overviewAuditInterval {
		return true
	}
	s.overviewAt.Store(e.KeyID, now)
	e.Type = "admin.overview_viewed"
	e.Status = 200
	return s.store.Append(r.Context(), e) == nil
}

func (s *Service) enroll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string `json:"id"`
		Gateway  string `json:"gateway"`
		Model    string `json:"model"`
		Revision string `json:"revision"`
		Capacity int    `json:"capacity"`
	}
	if decode(w, r, &in) != nil {
		deny(w, 400)
		return
	}
	u, err := url.Parse(in.Gateway)
	if err != nil || !validGatewayURL(u) {
		deny(w, 400)
		return
	}
	// Enrollment files may only name the gateway certificate's actual host.
	if s.gatewayCert.Load().VerifyHostname(u.Hostname()) != nil {
		respond(w, 400, map[string]string{"error": "gateway_certificate_host_mismatch"})
		return
	}
	if in.Model == "" {
		in.Model = catalog.DefaultAlias
	}
	if in.Revision == "" {
		in.Revision = defaultRevision
	}
	if in.Capacity == 0 {
		in.Capacity = 1
	}
	n := config.Node{
		ID:            in.ID,
		URL:           "https://agent.invalid",
		Model:         in.Model,
		UpstreamModel: in.Model,
		Revision:      in.Revision,
		Capacity:      in.Capacity,
		Connection:    "outbound",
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
	expiry := time.Now().Add(10 * time.Minute)
	e := event.FromContext(r.Context())
	if s.store.IssueJoin(r.Context(), TokenHash(token), n, expiry, e.Actor) != nil {
		respond(w, 409, map[string]string{"error": "enrollment_not_created"})
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="connection.json"`)
	respond(w, 201, Bundle{1, in.Gateway, string(s.authority.PEM), token, expiry.UTC().Format(time.RFC3339), n.ID})
}

// actionRequest is the body of a model action: what the dashboard sends and what deploy builds.
type actionRequest struct {
	Action string `json:"action"`
	GPU    string `json:"gpu"`
	Slots  int    `json:"slots"`
	Ctx    int    `json:"ctx_per_slot"`
	// OnDemand loads the model with the first request and unloads it after IdleSeconds (0 = default) without requests.
	// Left out, both keep what the node's plan has; a node without plan loads on demand from slot 1 on.
	OnDemand    *bool `json:"on_demand"`
	IdleSeconds *int  `json:"idle_seconds"`
	// Approve is the SHA-256 of an agent-supplied local file the operator confirms in the GUI.
	Approve string `json:"approve_sha256"`
	// OverrideImport stops or restarts the model although a client announced a running import.
	OverrideImport bool `json:"override_import"`
}

func (s *Service) action(w http.ResponseWriter, r *http.Request) {
	var in actionRequest
	if decode(w, r, &in) != nil || !validAction(in.Action, in.GPU, in.Slots, in.Ctx) ||
		in.IdleSeconds != nil && !validIdle(*in.IdleSeconds) {
		deny(w, 400)
		return
	}
	devices, err := s.store.Devices(r.Context())
	if err != nil {
		deny(w, 503)
		return
	}
	n := activeNode(devices, r.PathValue("id"))
	if n.ID == "" {
		deny(w, 404)
		return
	}
	status, body := s.applyAction(r.Context(), n, in)
	respond(w, status, body)
}

// rejected is the body of a bare deny.
var rejected = map[string]string{"error": "control request rejected"}

// applyAction stores the plan for node n; the dashboard's action and deploy both end here.
func (s *Service) applyAction(ctx context.Context, n config.Node, in actionRequest) (int, any) {
	if n.Connection != "outbound" {
		return 409, map[string]string{"error": "outbound_agent_required"}
	}
	if status, body := s.importRunning(ctx, n.ID, in); status != 0 {
		return status, body
	}
	if p, ok := catalog.Lookup(n.Model); ok && p.Source == catalog.HubSource && in.Action != "stop" {
		// A library model must not be removed between this check and the stored plan (hubRemove looks at the plans).
		s.hubMu.Lock()
		defer s.hubMu.Unlock()
	}
	p := management.Plan{Generation: randomID("op_"), Action: in.Action, GPU: in.GPU, Slots: in.Slots, CtxPerSlot: in.Ctx}
	p.OnDemand, p.IdleSeconds = s.demandChoice(ctx, n, in.OnDemand, in.IdleSeconds)
	if p.GPU == "" {
		p.GPU = "auto"
	}
	if in.Action != "stop" {
		if code := s.modelRefusal(n); code != "" {
			return 409, map[string]string{"error": code}
		}
		m, status, code := s.pinModel(ctx, n, in.Approve)
		switch {
		case status != 0 && code == "":
			return status, rejected
		case status != 0:
			return status, map[string]string{"error": code}
		}
		p.Model = m
	}
	e := event.FromContext(ctx)
	if s.store.SetPlan(ctx, n.ID, p, e.Actor, e.KeyID, e.UserID) != nil {
		return 503, rejected
	}
	return 202, p
}

// demandChoice is the on-demand setting of a new plan: the request's value, else the node's current plan, else the
// choice stored when its model was added, else the default (only the main model of a machine stays loaded).
func (s *Service) demandChoice(ctx context.Context, n config.Node, onDemand *bool, idle *int) (bool, int) {
	cur, err := s.store.Plan(ctx, n.ID)
	if err != nil {
		cur = &management.Plan{OnDemand: n.Slot >= 1}
		if stored, e := s.store.NodeDemands(ctx); e == nil {
			if d, ok := stored[n.ID]; ok {
				cur = &management.Plan{OnDemand: d.OnDemand, IdleSeconds: d.IdleSeconds}
			}
		}
	}
	if onDemand == nil {
		return cur.OnDemand, cur.IdleSeconds
	}
	if idle == nil {
		return *onDemand, cur.IdleSeconds
	}
	return *onDemand, *idle
}

// activeNode returns the non-revoked device node with the given id, or the zero Node.
func activeNode(devices []store.Device, id string) config.Node {
	var n config.Node
	for _, d := range devices {
		if d.Node.ID == id && !d.Revoked {
			n = d.Node
		}
	}
	return n
}

// pinModel returns the pinned catalog model for n, resolving and pinning it on first use. A non-zero status
// is the HTTP status to answer with; code is the error code for it (empty means a bare deny).
func (s *Service) pinModel(ctx context.Context, n config.Node, approve string) (m management.Model, status int, code string) {
	m, err := s.store.PinnedModel(ctx, n.Model)
	if err != nil {
		if m, status, code = s.resolveAndPin(ctx, n, approve); status != 0 {
			return m, status, code
		}
	}
	if s.localConflict(n.ID, m) || n.ModelSHA256 != "" && n.ModelSHA256 != m.SHA256 {
		return m, 409, "model_hash_conflict"
	}
	return m, 0, ""
}

// resolveAndPin pins a model that has no pin yet: the agent's own file for local entries, else the Hugging Face
// resolution, falling back to the agent's file (explicitly approved) when Hugging Face cannot be reached.
func (s *Service) resolveAndPin(ctx context.Context, n config.Node, approve string) (management.Model, int, string) {
	if p, _ := catalog.Lookup(n.Model); p.Local {
		return s.pinFromAgent(ctx, n.ID, n.Model, approve)
	}
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	m, err := s.resolve(rctx, &http.Client{Timeout: 20 * time.Second}, n.Model)
	if err != nil {
		if err.Error() == "catalog_unreachable" && approve != "" {
			return s.pinFromAgent(ctx, n.ID, n.Model, approve)
		}
		return m, 502, err.Error()
	}
	if m, err = s.store.PinModel(ctx, m); err != nil {
		return m, 503, ""
	}
	return m, 0, ""
}

func (s *Service) revoke(w http.ResponseWriter, r *http.Request) {
	e := event.FromContext(r.Context())
	id := r.PathValue("id")
	if s.store.Revoke(r.Context(), id, e.Actor) != nil {
		deny(w, 409)
		return
	}
	_ = s.store.DropNodeDemand(r.Context(), id)
	_ = s.store.DropSlotStart(r.Context(), id)
	s.rev.markRevoked(id) // before returning: revocation must be effective immediately
	s.broker.CancelNode(id)
	s.pool.Heartbeat(id, false, 0)
	s.mu.Lock()
	if devices, err := s.store.Devices(r.Context()); err == nil {
		s.revokeSlotsOf(r.Context(), devices, id, e.Actor)
	}
	s.revokedAt = time.Time{} // the machine's agent learns of a revoked slot with its next heartbeat
	s.mu.Unlock()
	respond(w, 200, map[string]bool{"revoked": true})
}
func (s *Service) recentAudit(w http.ResponseWriter, r *http.Request) {
	e := event.FromContext(r.Context())
	e.Type = "admin.audit_viewed"
	e.Status = 200
	if s.store.Append(r.Context(), e) != nil {
		deny(w, 503)
		return
	}
	records, err := s.store.Recent(r.Context(), 100)
	if err != nil {
		deny(w, 503)
		return
	}
	respond(w, 200, records)
}

// defaultRevision is the revision of the built-in catalog model, used when enrollment names none.
const defaultRevision = "catalog-gemma4-q4_0-v1"

// validGatewayURL accepts only a bare https origin; anything else could smuggle credentials or paths into enrollment files.
func validGatewayURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

// validAction bounds a model action request; ctx 0 means "keep the node's current value".
func validAction(action, gpu string, slots, ctx int) bool {
	validCtx := ctx == 0 || (ctx >= management.MinCtxPerSlot && ctx <= management.MaxCtxPerSlot)
	validName := action == "download" || action == "start" || action == "stop"
	validGPU := gpu == "" || gpu == "auto" || gpu == "cpu"
	return slots >= 0 && slots <= management.MaxSlots && validCtx && validName && validGPU
}

// validIdle bounds the unload delay of an on-demand model; 0 means the default.
func validIdle(seconds int) bool {
	return seconds == 0 || seconds >= management.MinIdleSeconds && seconds <= management.MaxIdleSeconds
}

// maxReportedLayers bounds the reported model layer count.
const maxReportedLayers = 10000

// validReport accepts bounded metadata only; arbitrary engine text is never stored.
func validReport(r management.Report) bool {
	knownCodes := (management.ValidState(r.State) || r.State == stateUnknown) &&
		(management.ValidError(r.Error) || r.Error == errorUnknown)
	return knownCodes && validBounds(r) && validProfile(r)
}

func validBounds(r management.Report) bool {
	return len(r.GPU) <= 512 && r.VRAMBytes <= 1<<50 && r.RAMBytes <= 1<<50 && r.Instances >= 0 && r.Instances <= 16 &&
		r.FreeBytes <= 1<<60 && len(r.OS) < 32 && len(r.Arch) < 32 && r.CPUs >= 0 && r.CPUs <= 65536 &&
		len(r.Generation) < 128 && r.Downloaded >= 0 && r.Total >= 0 && (r.SHA256 == "" || len(r.SHA256) == 64) &&
		validLocalReport(r) && validLedger(r.Ledger)
}

func validLedger(l *management.Ledger) bool {
	const limit = 1 << 50
	return l == nil || l.RAMUsed <= limit && l.RAMFree <= limit && l.VRAMUsed <= limit && l.VRAMFree <= limit
}

func validProfile(r management.Report) bool {
	if r.Slots < 0 || r.Slots > management.MaxSlots ||
		!(r.CtxPerSlot == 0 || (r.CtxPerSlot >= management.MinReportedCtxPerSlot && r.CtxPerSlot <= management.MaxCtxPerSlot)) ||
		len(r.EngineVersion) > 32 ||
		r.GPULayers < 0 || r.GPULayers > r.TotalLayers || r.TotalLayers > maxReportedLayers {
		return false
	}
	return validVersionText(r.EngineVersion, "")
}

// validVersionText accepts letters, digits and . _ - plus the extra characters; empty is valid.
func validVersionText(s, extra string) bool {
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-"+extra, c)) {
			return false
		}
	}
	return true
}

// maxAgentVersion bounds a semver with pre-release and "+" build metadata.
const maxAgentVersion = 64
