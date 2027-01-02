// Package agentsession is calling's thin client for whagent-net's
// SessionService. It starts and stops the test session that acts for the
// tester. It never sends turns or reads transcripts.
package agentsession

import (
	"context"
	"errors"

	"google.golang.org/grpc"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// ErrRefused is returned when whagent-net refuses a call. The reply text is
// dropped, so no caller can log it.
var ErrRefused = errors.New("calling/agentsession: session refused")

// ErrUnreadable is returned when the agent definition could not be read or
// had no privacy setting to read.
var ErrUnreadable = errors.New("calling/agentsession: agent could not be read")

// ErrStopFailed is returned when whagent-net did not confirm a stop.
var ErrStopFailed = errors.New("calling/agentsession: stop failed")

// ErrNotConfigured is returned when calling cannot open its whagent-net
// connection with the settings it has. The underlying text is dropped.
var ErrNotConfigured = errors.New("calling/agentsession: not configured")

// Identity is a Keycloak subject: the issuer and the subject together.
type Identity struct {
	Iss string
	Sub string
}

// DialConfig is what calling needs to reach whagent-net signed in with its
// own service account.
type DialConfig struct {
	Address      string
	AuthMode     grpcauth.AuthMode
	TokenURL     string
	ClientID     string
	ClientSecret string
}

// Client calls whagent-net's SessionService over an open connection. A Client
// from New wraps a caller-owned connection; a Client from Dial owns its
// connection and is closed with Close.
type Client struct {
	rpc  whagentpb.SessionServiceClient
	conn *grpcclient.Client
}

// New wraps conn. The caller owns the connection and closes it.
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{rpc: whagentpb.NewSessionServiceClient(conn)}
}

// Dial opens a connection to whagent-net signed in with calling's own service
// account (client credentials), never the signed-in operator's token. The
// caller must Close the returned Client.
func Dial(ctx context.Context, cfg DialConfig) (*Client, error) {
	if cfg.Address == "" {
		return nil, ErrNotConfigured
	}
	mode := cfg.AuthMode
	if mode == "" {
		mode = grpcauth.AuthModeNone
	}
	authOpt, err := grpcauth.NewServiceAccountDialOption(grpcauth.ClientConfig{
		Mode:         mode,
		TokenURL:     cfg.TokenURL,
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
	})
	if err != nil {
		return nil, ErrNotConfigured
	}
	conn, err := grpcclient.NewClient(ctx, cfg.Address, authOpt)
	if err != nil {
		return nil, ErrNotConfigured
	}
	return &Client{
		rpc:  whagentpb.NewSessionServiceClient(conn.GetConnection()),
		conn: conn,
	}, nil
}

// Close closes the connection Dial opened. It is a no-op on a Client from New.
func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// SessionsPrivate reports whether agentID's sessions are private, by reading
// the current agent definition with GetAgent.
func (c *Client) SessionsPrivate(ctx context.Context, agentID string) (bool, error) {
	resp, err := c.rpc.GetAgent(ctx, &whagentpb.GetAgentRequest{AgentId: agentID})
	if err != nil || resp.GetCurrent() == nil {
		return false, ErrUnreadable
	}
	return resp.GetCurrent().GetPrivateSessions(), nil
}

// StartTestSession starts a session for agentID that acts as tester, and
// returns the new session's id.
func (c *Client) StartTestSession(ctx context.Context, agentID string, tester Identity) (string, error) {
	resp, err := c.rpc.StartSession(ctx, &whagentpb.StartSessionRequest{
		AgentId: agentID,
		OnBehalfOf: &whagentpb.Subject{
			Iss:  tester.Iss,
			Sub:  tester.Sub,
			Kind: whagentpb.SubjectKind_SUBJECT_KIND_HUMAN,
		},
	})
	if err != nil || resp.GetSession().GetSessionId() == "" {
		return "", ErrRefused
	}
	return resp.GetSession().GetSessionId(), nil
}

// StopSession stops sessionID.
func (c *Client) StopSession(ctx context.Context, sessionID string) error {
	if _, err := c.rpc.StopSession(ctx, &whagentpb.StopSessionRequest{SessionId: sessionID}); err != nil {
		return ErrStopFailed
	}
	return nil
}
