// Package agentsession is calling's thin client for whagent-net's
// SessionService. It starts and stops the test session that acts for the
// tester. It never sends turns or reads transcripts.
package agentsession

import (
	"context"
	"errors"

	"google.golang.org/grpc"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// ErrRefused is returned when whagent-net refuses a call. The reply text is
// dropped, so no caller can log it.
var ErrRefused = errors.New("calling/agentsession: session refused")

// ErrNotImplemented marks a method whose body lands in a later phase.
var ErrNotImplemented = errors.New("calling/agentsession: not implemented")

// Identity is a Keycloak subject: the issuer and the subject together.
type Identity struct {
	Iss string
	Sub string
}

// Client calls whagent-net's SessionService over an open connection.
type Client struct {
	rpc whagentpb.SessionServiceClient
}

// New wraps conn. The caller owns the connection and closes it.
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{rpc: whagentpb.NewSessionServiceClient(conn)}
}

// SessionsPrivate reports whether agentID's sessions are private, by reading
// the current agent definition with GetAgent.
func (c *Client) SessionsPrivate(ctx context.Context, agentID string) (bool, error) {
	_ = ctx
	_ = agentID
	return false, ErrNotImplemented
}

// StartTestSession starts a session for agentID that acts as tester, and
// returns the new session's id.
func (c *Client) StartTestSession(ctx context.Context, agentID string, tester Identity) (string, error) {
	_ = ctx
	_ = agentID
	_ = tester
	return "", ErrNotImplemented
}

// StopSession stops sessionID.
func (c *Client) StopSession(ctx context.Context, sessionID string) error {
	_ = ctx
	_ = sessionID
	return ErrNotImplemented
}
