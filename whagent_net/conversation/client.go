package conversation

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// Config holds the host's seams and the agent definition new sessions start from.
type Config struct {
	// AgentID is the whagent agent definition that new sessions start from.
	AgentID string
	Store   Store
	Hook    Hook
	// Logger defaults to slog.Default.
	Logger *slog.Logger
}

// DialConfig is the host's service-account connection to whagent-net api.
type DialConfig struct {
	Address      string
	TokenURL     string
	ClientID     string
	ClientSecret string
}

// Client sends one user's turns through whagent-net's SessionService.
type Client struct {
	conn *grpcclient.Client
	rpc  whagentpb.SessionServiceClient
	cfg  Config
	log  *slog.Logger
}

// NewClient dials whagent-net api with the host's service-account credentials.
// The signed-in user is asserted per call as on_behalf_of, never as the
// transport credential.
func NewClient(ctx context.Context, dial DialConfig, cfg Config) (*Client, error) {
	authOpt, err := grpcauth.NewServiceAccountDialOption(grpcauth.ClientConfig{
		Mode:         grpcauth.AuthModeOIDC,
		TokenURL:     dial.TokenURL,
		ClientID:     dial.ClientID,
		ClientSecret: dial.ClientSecret,
	})
	if err != nil {
		return nil, fmt.Errorf("conversation whagent auth: %w", err)
	}
	conn, err := grpcclient.NewClient(ctx, dial.Address, authOpt)
	if err != nil {
		return nil, fmt.Errorf("conversation whagent client: %w", err)
	}
	c := NewClientWithRPC(whagentpb.NewSessionServiceClient(conn.GetConnection()), cfg)
	c.conn = conn
	return c, nil
}

// NewClientWithRPC builds a client over an existing SessionService client,
// for hosts with their own transport and for tests.
func NewClientWithRPC(rpc whagentpb.SessionServiceClient, cfg Config) *Client {
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Client{rpc: rpc, cfg: cfg, log: log}
}

// Close closes the dialed connection; it does nothing for NewClientWithRPC.
func (c *Client) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// Send appends in as the user's next turn on their private conversation.
// Scaffold stub: it fails closed as misconfigured until the send path lands.
func (c *Client) Send(ctx context.Context, user User, in Input) Result {
	return Result{Outcome: OutcomeMisconfigured, Cause: CauseMisconfigured}
}
