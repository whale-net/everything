package server

import (
	"context"
	"fmt"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// RegistryClient holds the typed app-registry-api clients the MCP tools
// call. Every RPC forwards the caller's own token (see CallerContext); a
// call whose context carries none fails client-side.
type RegistryClient struct {
	conn        *grpcclient.Client
	Environment pb.EnvironmentRegistryClient
	App         pb.AppRegistryClient
	Promotion   pb.PromotionRegistryClient
	Artifact    pb.ArtifactRegistryClient
	Release     pb.ReleaseRegistryClient
}

// NewRegistryClient dials app-registry-api at address with strict
// per-call user-token credentials.
func NewRegistryClient(ctx context.Context, address string) (*RegistryClient, error) {
	conn, err := grpcclient.NewClient(ctx, address, grpcauth.NewUserTokenDialOption(grpcauth.AuthModeOIDC))
	if err != nil {
		return nil, fmt.Errorf("connect to app-registry-api at %s: %w", address, err)
	}
	c := conn.GetConnection()
	return &RegistryClient{
		conn:        conn,
		Environment: pb.NewEnvironmentRegistryClient(c),
		App:         pb.NewAppRegistryClient(c),
		Promotion:   pb.NewPromotionRegistryClient(c),
		Artifact:    pb.NewArtifactRegistryClient(c),
		Release:     pb.NewReleaseRegistryClient(c),
	}, nil
}

// Close closes the underlying gRPC connection.
func (c *RegistryClient) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}
