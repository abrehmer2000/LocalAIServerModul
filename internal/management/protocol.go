package management

import "localaiserver/internal/config"

// Wire types of the join and heartbeat endpoints. Both sides (gateway control plane and node agent)
// use these definitions; the JSON field names are part of the protocol and must not change.

// JoinRequest enrolls a node with a one-time token and a certificate signing request.
type JoinRequest struct {
	Token string `json:"token"`
	CSR   string `json:"csr"`
}

// Identity is the join/renew answer: the node record, its client certificate and the gateway CA.
type Identity struct {
	Node        config.Node `json:"node"`
	Certificate string      `json:"certificate"`
	CA          string      `json:"ca"`
}

// HeartbeatResponse carries the lease length and the currently desired plan.
type HeartbeatResponse struct {
	Lease int   `json:"lease_seconds"`
	Plan  *Plan `json:"plan,omitempty"`
}

// Heartbeat is the periodic node message: readiness plus an optional status report.
type Heartbeat struct {
	Report *Report `json:"report,omitempty"`
	Ready  bool    `json:"ready"`
}
