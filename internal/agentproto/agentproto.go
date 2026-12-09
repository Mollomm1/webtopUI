// Package agentproto holds the messages between webtopui-agent and the
// manager's agent endpoint (ADR 0024).
//
// Agent → manager (HTTPS, HTTP/2, client certificate after enrollment):
//
//	POST /agent/v1/enroll        EnrollRequest → EnrollResponse (join token, no certificate)
//	POST /agent/v1/heartbeat     Heartbeat → HeartbeatResponse
//	POST /agent/v1/renew         RenewRequest → RenewResponse
//	GET  /agent/v1/tunnel        HTTP/1.1 Upgrade: webtopui-tunnel/1 (reverse tunnel)
//	POST /agent/v1/relay/proxy   full-duplex stream: a session's egress proxy connection
//	POST /agent/v1/relay/webhook full-duplex stream: a session's audit webhook connection
//	POST /agent/v1/relay/dns     one DNS message (UDP semantics) → the answer
//
// Manager → agent (HTTP/2 requests through the reverse tunnel):
//
//	GET  /v1/info                Info
//	ANY  /v1/docker/...          the Docker Engine API (allowlisted)
//	POST /v1/dial?network=&addr= full-duplex stream to a session container
package agentproto

import (
	"time"

	"webtopui/internal/hoststats"
)

// Paths of the manager's agent endpoint.
const (
	PathEnroll    = "/agent/v1/enroll"
	PathHeartbeat = "/agent/v1/heartbeat"
	PathRenew     = "/agent/v1/renew"
	PathRelay     = "/agent/v1/relay/" // + proxy | webhook | dns
)

// Paths the agent serves through the tunnel.
const (
	PathInfo   = "/v1/info"
	PathDocker = "/v1/docker"
	PathDial   = "/v1/dial"
)

// HeaderSource carries the session container's address (ip:port) of a relayed connection.
const HeaderSource = "X-Webtopui-Source"

// HeaderAgentVersion is sent by agents on every request.
const HeaderAgentVersion = "X-Webtopui-Agent-Version"

// EnrollRequest asks for a certificate with a join token.
type EnrollRequest struct {
	TokenID string `json:"token_id"`
	Secret  string `json:"secret"`
	Name    string `json:"name"`
	CSR     string `json:"csr"` // PEM
	// InstanceID is the cloud instance id when an autoscaler created the host.
	InstanceID string           `json:"instance_id,omitempty"`
	Status     hoststats.Status `json:"status"`
	Version    string           `json:"version"`
}

// EnrollResponse is the agent's identity.
type EnrollResponse struct {
	HostID string `json:"host_id"`
	Cert   string `json:"cert"` // PEM
	CA     string `json:"ca"`   // PEM
	Config Config `json:"config"`
}

// Config is what the manager tells agents at every heartbeat.
type Config struct {
	// Replicas are the manager replicas' agent endpoints; the agent keeps a
	// tunnel to each.
	Replicas []Replica `json:"replicas"`
	Relay    Relay     `json:"relay"`
	// HeartbeatSeconds is the heartbeat interval.
	HeartbeatSeconds int `json:"heartbeat_seconds"`
	// SessionPool is the address pool of session networks (the only
	// destinations /v1/dial accepts).
	SessionPool string `json:"session_pool"`
	// InstanceID and ContainerPrefix tag the containers webtopUI manages.
	InstanceID      string `json:"instance_id"`
	ContainerPrefix string `json:"container_prefix"`
	// BindRoots are host directories session containers may bind (besides
	// the storage directory).
	BindRoots []string `json:"bind_roots"`
}

// Replica is one manager replica.
type Replica struct {
	ID   string `json:"id"`
	Addr string `json:"addr"` // host:port
}

// Relay are the ports at which the agent accepts session traffic for the
// manager (0 = off). Session containers reach them at the agent's address
// on their network.
type Relay struct {
	Proxy   int `json:"proxy"`
	DNS     int `json:"dns"`
	Webhook int `json:"webhook"`
}

// Heartbeat reports the host's state.
type Heartbeat struct {
	Status        hoststats.Status `json:"status"`
	SelfContainer string           `json:"self_container"`
	Version       string           `json:"version"`
	// Tunnels are the replica ids the agent has a tunnel to.
	Tunnels []string `json:"tunnels"`
}

// HeartbeatResponse answers a heartbeat.
type HeartbeatResponse struct {
	Config Config `json:"config"`
	// Renew asks the agent to renew its certificate now.
	Renew bool `json:"renew"`
}

// RenewRequest asks for a new certificate for the same key.
type RenewRequest struct {
	CSR string `json:"csr"`
}

// RenewResponse is the new certificate.
type RenewResponse struct {
	Cert     string    `json:"cert"`
	NotAfter time.Time `json:"not_after"`
}

// Info describes the agent (GET /v1/info).
type Info struct {
	HostID        string `json:"host_id"`
	Version       string `json:"version"`
	SelfContainer string `json:"self_container"`
	// StorageRoot is the host directory under which storage mounts are made.
	StorageRoot string `json:"storage_root"`
}
