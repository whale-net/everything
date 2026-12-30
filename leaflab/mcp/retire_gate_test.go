package main

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
)

type retireCountingClient struct {
	*fakeLeafLabClient
	retired int
}

func (c *retireCountingClient) RetireSensor(context.Context, *leaflabapipb.RetireSensorRequest, ...grpc.CallOption) (*leaflabapipb.RetireSensorResponse, error) {
	c.retired++
	return &leaflabapipb.RetireSensorResponse{}, nil
}

func TestRetireSensorTool_RefusesAReadOnlyCredential(t *testing.T) {
	client := &retireCountingClient{fakeLeafLabClient: &fakeLeafLabClient{}}
	handler, err := NewMCPHandler(Config{}, client,
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn}})
	require.NoError(t, err)

	res, err := connectWriteGate(t, handler, "ll_opaque").CallTool(context.Background(),
		&mcp.CallToolParams{Name: "retire_sensor", Arguments: map[string]any{"sensor_id": 4}})
	require.NoError(t, err)

	assert.True(t, res.IsError)
	require.Len(t, res.Content, 1)
	assert.Equal(t, noChangeAccessMsg, res.Content[0].(*mcp.TextContent).Text)
	assert.Zero(t, client.retired)
}
