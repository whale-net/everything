package setuphelp

import (
	"context"
	"fmt"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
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
	return "", errNotImplemented
}

// SendTurn sends input as a new turn to sessionID.
func (c *WhagentClient) SendTurn(ctx context.Context, sessionID, input string) (int32, error) {
	return 0, errNotImplemented
}

// GetSession reads a session's current state.
func (c *WhagentClient) GetSession(ctx context.Context, sessionID string) (*whagentpb.Session, error) {
	return nil, errNotImplemented
}

// ReadTranscript reads a session's transcript events from fromSeq onward.
func (c *WhagentClient) ReadTranscript(ctx context.Context, sessionID string, fromSeq int64) (*whagentpb.ReadTranscriptResponse, error) {
	return nil, errNotImplemented
}
