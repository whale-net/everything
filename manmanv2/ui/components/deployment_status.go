package components

import (
	"sort"

	"github.com/whale-net/everything/manmanv2/connectaddr"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// DeploymentStatus is the gamer-facing rollup of a deployment's latest session state.
type DeploymentStatus string

const (
	DeploymentRunning DeploymentStatus = "running"
	DeploymentStopped DeploymentStatus = "stopped"
	// DeploymentNeverDeployed is a deployment with no session yet.
	DeploymentNeverDeployed DeploymentStatus = "never_deployed"
)

// Label is the sentence-case badge text ("Running", "Never deployed").
func (s DeploymentStatus) Label() string {
	return StatusLabel(string(s))
}

// LatestSession returns the newest session for a deployment, or nil.
//
// Newest is determined by started_at, falling back to the highest session_id
// when started_at is 0 or tied (a pending session has started_at == 0). The
// input slice is never mutated; the caller's ordering is not guaranteed.
func LatestSession(sessions []*manmanpb.Session) *manmanpb.Session {
	var latest *manmanpb.Session
	for _, s := range sessions {
		if s == nil {
			continue
		}
		if latest == nil {
			latest = s
			continue
		}
		if s.GetStartedAt() > latest.GetStartedAt() {
			latest = s
		} else if s.GetStartedAt() == latest.GetStartedAt() && s.GetSessionId() > latest.GetSessionId() {
			latest = s
		}
	}
	return latest
}

// SortSessionsNewestFirst sorts sessions newest-first, in place.
//
// This uses the same ordering rule as LatestSession (#1531, FR8/FR9): by
// started_at descending, tie-broken by session_id descending -- so a
// deployment's session-history list matches the "latest session" a caller
// would independently derive via LatestSession, rather than the two
// disagreeing whenever the RPC's own return order isn't already
// deterministic. Callers that need the caller's own slice order preserved
// (e.g. LatestSession itself) must not use this function.
func SortSessionsNewestFirst(sessions []*manmanpb.Session) {
	sort.SliceStable(sessions, func(i, j int) bool {
		si, sj := sessions[i], sessions[j]
		if si.GetStartedAt() != sj.GetStartedAt() {
			return si.GetStartedAt() > sj.GetStartedAt()
		}
		return si.GetSessionId() > sj.GetSessionId()
	})
}

// ComputeDeploymentStatus maps a latest session to the two-state gamer-facing rollup.
//
// Session.status == "running" maps to DeploymentRunning. Every other status
// (including nil, empty, and unrecognised values) maps to DeploymentStopped —
// fail closed.
func ComputeDeploymentStatus(latest *manmanpb.Session) DeploymentStatus {
	if latest == nil {
		return DeploymentStopped
	}
	if latest.GetStatus() == "running" {
		return DeploymentRunning
	}
	return DeploymentStopped
}

// ConnectAddress is one displayable host:port pair.
type ConnectAddress struct {
	Address  string // "<host_public_address>:<host_port>"
	Port     int32
	Protocol string // "TCP" | "UDP"
}

// ComputeConnectAddresses maps connectaddr.Derive to display pairs. Returns
// nil when the derivation is unavailable.
func ComputeConnectAddresses(hostPublicAddress string, portBindings []*manmanpb.PortBinding) []ConnectAddress {
	res := connectaddr.Derive(hostPublicAddress, portBindings)
	if res.Unavailable {
		return nil
	}
	addresses := make([]ConnectAddress, 0, len(res.Entries))
	for _, e := range res.Entries {
		addresses = append(addresses, ConnectAddress{Address: e.Address(), Port: e.Port, Protocol: e.Protocol})
	}
	return addresses
}
