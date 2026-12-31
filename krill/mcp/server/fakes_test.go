package server

// Shared helpers for this package's unit tests.

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// requestWithExtra builds the minimal mcp.Request PersonaMiddleware reads.
func requestWithExtra(extra *mcp.RequestExtra) mcp.Request {
	return &mcp.ServerRequest[*mcp.CallToolParams]{Extra: extra}
}

// ── in-memory client/server plumbing ─────────────────────────────────────────

// newTestServer builds a server and its Registry. A non-empty persona is
// every request's resolved Persona; an empty one leaves it unresolved, like an
// unauthenticated caller.
func newTestServer(persona Persona) (*mcp.Server, *Registry) {
	srv := mcp.NewServer(Implementation, nil)
	if persona != "" {
		srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				return next(withPersona(ctx, persona), method, req)
			}
		})
	}
	return srv, &Registry{server: srv}
}

// connectClient connects an in-memory client to srv (see
// mcp.NewInMemoryTransports) and returns the client session, ready to
// CallTool against whatever was registered on srv before this was called.
func connectClient(t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	return cs
}

// textOf concatenates every TextContent block in res.Content -- the error
// message a rejected call's Content carries (see ToolHandlerFor's doc: "an
// error result is ... packed into CallToolResult.Content, with IsError
// set").
func textOf(res *mcp.CallToolResult) string {
	var sb string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb += tc.Text
		}
	}
	return sb
}
