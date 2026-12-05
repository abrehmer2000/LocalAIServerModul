package management

// Wire types of the join and heartbeat endpoints. Both sides (gateway control plane and node agent)
// use these definitions; the JSON field names are part of the protocol and must not change.

// JoinRequest enrolls a node with a one-time token and a certificate signing request.
type JoinRequest struct {
	Token string `json:"token"`
	CSR   string `json:"csr"`
}

// Identity is the join/renew answer: the node record, its client certificate and the gateway CA.
type Identity struct {
	Node        NodeDescriptor `json:"node"`
	Certificate string         `json:"certificate"`
	CA          string         `json:"ca"`
}

// HeartbeatResponse carries the lease length, the desired plan and the granted capacity.
type HeartbeatResponse struct {
	Lease int   `json:"lease_seconds"`
	Plan  *Plan `json:"plan,omitempty"`
	// Capacity is the slot count the administrator granted; 0 from older gateways means unchanged.
	Capacity int `json:"capacity,omitempty"`
	// SlotGrants are enrollments for further models of this machine, delivered once to the authenticated parent
	// device only. RevokedSlots are the node IDs of its slot devices the administrator has revoked.
	SlotGrants   []SlotGrant `json:"slot_grants,omitempty"`
	RevokedSlots []string    `json:"revoked_slots,omitempty"`
}

// MaxModelSlots is how many models (slots) one machine can serve: the main model, the embedding companion and two more.
const MaxModelSlots = 4

// SlotGrant lets the agent enroll slot Slot as a node of its own. Gateway and CA are those of the parent device.
type SlotGrant struct {
	Slot   int    `json:"slot"`
	NodeID string `json:"node_id"`
	Token  string `json:"token"`
	// ExistingModel is the path of a GGUF file on the agent's machine; empty = the model comes from the catalog.
	ExistingModel string `json:"existing_model,omitempty"`
}

// NodeDescriptor is the wire and storage form of an enrolled node.
type NodeDescriptor struct {
	Connection    string `json:"connection,omitempty"`
	ModelSHA256   string `json:"model_sha256,omitempty"`
	ID            string `json:"id"`
	URL           string `json:"url"`
	Model         string `json:"model"`
	UpstreamModel string `json:"upstream_model"`
	Revision      string `json:"revision"`
	Capacity      int    `json:"capacity"`
	CAFile        string `json:"ca_file,omitempty"`
	KeyEnv        string `json:"key_env,omitempty"`
	// Embedding marks a static node as embedding server, so its alias need not be the catalog one.
	Embedding bool `json:"embedding,omitempty"`
	// DeviceID is the parent device (the machine's main node) of a model slot added from the central; empty otherwise.
	DeviceID string `json:"device_id,omitempty"`
	// Slot is the model slot (2..MaxModelSlots-1) of such a node; 0 = not a granted slot.
	Slot int `json:"slot,omitempty"`
}

// Heartbeat is the periodic node message: readiness plus an optional status report.
type Heartbeat struct {
	Report *Report `json:"report,omitempty"`
	Ready  bool    `json:"ready"`
}
