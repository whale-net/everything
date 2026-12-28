package server

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type kindPlainInput struct{}

type kindSessionInput struct {
	KrillSessionID string `json:"krill_session_id"`
}

func kindHandler[In any](context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, struct{}, error) {
	return nil, struct{}{}, nil
}

func kindToolNames(t *testing.T, srv *mcp.Server) []string {
	t.Helper()
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	var names []string
	for tool, err := range cs.Tools(ctx, nil) {
		require.NoError(t, err)
		names = append(names, tool.Name)
	}
	return names
}

func registerOneOfEachKind(reg *Registry) {
	RegisterRead(reg, &mcp.Tool{Name: "read"}, kindHandler[kindPlainInput])
	RegisterOpsRead(reg, &mcp.Tool{Name: "ops_read"}, kindHandler[kindPlainInput])
	RegisterSideEffectRead(reg, &mcp.Tool{Name: "side_effect_read"}, kindHandler[kindPlainInput])
	RegisterWrite(reg, &mcp.Tool{Name: "write"}, []Persona{PersonaSwarmOperator}, kindHandler[kindSessionInput])
	RegisterOpsWrite(reg, &mcp.Tool{Name: "ops_write"}, kindHandler[kindSessionInput])
	var unclassified toolKind
	addTool(reg, unclassified, &mcp.Tool{Name: "unclassified"}, kindHandler[kindPlainInput])
}

func TestReadOnlyRegistry_AddsOnlyPureReads(t *testing.T) {
	srv := mcp.NewServer(Implementation, nil)
	reg := NewReadOnlyRegistry(srv)
	registerOneOfEachKind(reg)
	assert.ElementsMatch(t, []string{"read", "ops_read"}, kindToolNames(t, srv))
	assert.False(t, reg.NeedsKrillSession(), "a tool that was left out must not count")
}

func TestRegistry_AddsEveryKind(t *testing.T) {
	srv := mcp.NewServer(Implementation, nil)
	registerOneOfEachKind(NewRegistry(srv))
	assert.ElementsMatch(t, []string{"read", "ops_read", "side_effect_read", "write", "ops_write", "unclassified"}, kindToolNames(t, srv))
}

func TestNeedsKrillSession(t *testing.T) {
	reg := NewRegistry(mcp.NewServer(Implementation, nil))
	RegisterRead(reg, &mcp.Tool{Name: "plain"}, kindHandler[kindPlainInput])
	assert.False(t, reg.NeedsKrillSession())
	RegisterRead(reg, &mcp.Tool{Name: "inferred"}, kindHandler[kindSessionInput])
	assert.True(t, reg.NeedsKrillSession())

	reg = NewRegistry(mcp.NewServer(Implementation, nil))
	RegisterRead(reg, &mcp.Tool{Name: "explicit", InputSchema: map[string]any{
		"type":       "object",
		"properties": map[string]any{"krill_session_id": map[string]any{"type": "string"}},
	}}, kindHandler[map[string]any])
	assert.True(t, reg.NeedsKrillSession(), "a hand-written schema counts too")
}
