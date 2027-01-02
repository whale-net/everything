package conversation

import (
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// FakeWhagent is an in-memory whagent-net SessionService for host tests. RPCs
// it does not implement reach the nil embedded client and panic.
type FakeWhagent struct {
	whagentpb.SessionServiceClient
}

// NewFakeWhagent returns an empty FakeWhagent.
func NewFakeWhagent() *FakeWhagent {
	return &FakeWhagent{}
}
