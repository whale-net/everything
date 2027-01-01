package setuphelp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

var (
	// ErrMissingIdentity is returned when a user has no linked Keycloak
	// identity; no session is started as the client itself.
	ErrMissingIdentity = errors.New("setuphelp: user has no linked identity")
	// ErrNotConfigured is returned when the whagent client has no RPC
	// session to call.
	ErrNotConfigured = errors.New("setuphelp: whagent client is not configured")
)

// WhagentClient is leaflab-ui's gRPC client to whagent-net's SessionService,
// authenticated with the UI's own service account (client-credentials grant)
// rather than the signed-in user's token.
type WhagentClient struct {
	conn *grpcclient.Client
	rpc  whagentpb.SessionServiceClient
}

// NewWhagentClient dials whagent-net api with leaflab-ui's service-account
// client credentials. The signed-in user is only ever asserted per call as
// on_behalf_of, never used as the transport credential.
func NewWhagentClient(ctx context.Context, cfg Config) (*WhagentClient, error) {
	if strings.TrimSpace(cfg.WhagentAddress) == "" {
		return nil, fmt.Errorf("setup help whagent address is not configured")
	}
	authOpt, err := grpcauth.NewServiceAccountDialOption(grpcauth.ClientConfig{
		Mode:         grpcauth.AuthModeOIDC,
		TokenURL:     cfg.TokenURL,
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
	})
	if err != nil {
		return nil, fmt.Errorf("setup help whagent auth: %w", err)
	}
	conn, err := grpcclient.NewClient(ctx, cfg.WhagentAddress, authOpt)
	if err != nil {
		return nil, fmt.Errorf("setup help whagent client: %w", err)
	}
	return &WhagentClient{
		conn: conn,
		rpc:  whagentpb.NewSessionServiceClient(conn.GetConnection()),
	}, nil
}

// Close closes the whagent-net gRPC connection.
func (c *WhagentClient) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// StartSession starts a whagent session for agentID on behalf of user. A user
// with no linked identity (empty issuer or sub) starts nothing.
func (c *WhagentClient) StartSession(ctx context.Context, agentID string, user User) (string, error) {
	if strings.TrimSpace(user.OIDCIssuer) == "" || strings.TrimSpace(user.OIDCSub) == "" {
		return "", ErrMissingIdentity
	}
	if c == nil || c.rpc == nil {
		return "", ErrNotConfigured
	}
	resp, err := c.rpc.StartSession(ctx, &whagentpb.StartSessionRequest{
		AgentId: agentID,
		OnBehalfOf: &whagentpb.Subject{
			Iss:  user.OIDCIssuer,
			Sub:  user.OIDCSub,
			Kind: whagentpb.SubjectKind_SUBJECT_KIND_HUMAN,
		},
	})
	if err != nil {
		return "", fmt.Errorf("start whagent session: %w", err)
	}
	sessionID := resp.GetSession().GetSessionId()
	if sessionID == "" {
		return "", fmt.Errorf("start whagent session: empty session id")
	}
	return sessionID, nil
}

// SendTurn sends input as a new turn to sessionID.
func (c *WhagentClient) SendTurn(ctx context.Context, sessionID, input string) (int32, error) {
	if c == nil || c.rpc == nil {
		return 0, ErrNotConfigured
	}
	resp, err := c.rpc.SendTurn(ctx, &whagentpb.SendTurnRequest{
		SessionId: sessionID,
		Input:     input,
	})
	if err != nil {
		return 0, fmt.Errorf("send whagent turn: %w", err)
	}
	return resp.GetTurn(), nil
}

// GetSession reads a session's current state.
func (c *WhagentClient) GetSession(ctx context.Context, sessionID string) (*whagentpb.Session, error) {
	if c == nil || c.rpc == nil {
		return nil, ErrNotConfigured
	}
	resp, err := c.rpc.GetSession(ctx, &whagentpb.GetSessionRequest{
		SessionId: sessionID,
	})
	if err != nil {
		return nil, fmt.Errorf("get whagent session: %w", err)
	}
	if resp.GetSession() == nil {
		return nil, fmt.Errorf("get whagent session: empty session")
	}
	return resp.GetSession(), nil
}

// ReadTranscript reads a session's transcript events from fromSeq onward.
func (c *WhagentClient) ReadTranscript(ctx context.Context, sessionID string, fromSeq int64) (*whagentpb.ReadTranscriptResponse, error) {
	if c == nil || c.rpc == nil {
		return nil, ErrNotConfigured
	}
	resp, err := c.rpc.ReadTranscript(ctx, &whagentpb.ReadTranscriptRequest{
		SessionId: sessionID,
		FromSeq:   fromSeq,
	})
	if err != nil {
		return nil, fmt.Errorf("read whagent transcript: %w", err)
	}
	return resp, nil
}
