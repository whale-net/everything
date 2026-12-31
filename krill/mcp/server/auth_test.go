// Covers PersonaMiddleware (auth.go) without HTTP or a database.
package server

import (
	"context"
	"testing"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/caller"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/whagent"
)

func TestPersonaMiddleware_RejectsWhenUnauthenticated(t *testing.T) {
	cases := []struct {
		name string
		req  mcp.Request
	}{
		{"no Extra at all", requestWithExtra(nil)},
		{"Extra with nil TokenInfo", requestWithExtra(&mcp.RequestExtra{})},
		{"TokenInfo with empty UserID", requestWithExtra(&mcp.RequestExtra{TokenInfo: &sdkauth.TokenInfo{UserID: ""}})},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var nextCalled bool
			next := mcp.MethodHandler(func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				nextCalled = true
				return nil, nil
			})

			_, err := PersonaMiddleware()(next)(context.Background(), "tools/call", tc.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unauthenticated")
			assert.False(t, nextCalled, "next must never run when caller identity does not resolve")
		})
	}
}

func TestPersonaMiddleware_ResolvesSwarmOperatorAndCallsNext(t *testing.T) {
	var nextCalled bool
	var gotPersona Persona
	next := mcp.MethodHandler(func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		nextCalled = true
		gotPersona = PersonaFromContext(ctx)
		return nil, nil
	})

	req := requestWithExtra(&mcp.RequestExtra{TokenInfo: &sdkauth.TokenInfo{UserID: "any-resolved-caller", Extra: map[string]any{auth.TokenInfoPersonaKey: "swarm_operator"}}})
	_, err := PersonaMiddleware()(next)(context.Background(), "tools/call", req)
	require.NoError(t, err)
	assert.True(t, nextCalled, "next must run once caller identity resolves")
	assert.Equal(t, PersonaSwarmOperator, gotPersona, "the auth door resolves every authenticated caller to PersonaSwarmOperator in M1 -- see auth.go's doc comment")
}

// A verified whagent-net claim is an agent, whatever persona the TokenInfo
// also names.
func TestPersonaMiddleware_WhagentClaimIsAnAgent(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"claim":             {caller.WhagentClaimExtraKey: &whagent.Claim{}},
		"claim and persona": {caller.WhagentClaimExtraKey: &whagent.Claim{}, auth.TokenInfoPersonaKey: "swarm_operator"},
	} {
		t.Run(name, func(t *testing.T) {
			var got Persona
			next := mcp.MethodHandler(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
				got = PersonaFromContext(ctx)
				return nil, nil
			})
			_, err := PersonaMiddleware()(next)(context.Background(), "tools/call", personaReq(extra))
			require.NoError(t, err)
			assert.Equal(t, PersonaAgent, got)
		})
	}
}

func TestPersonaFromContext_EmptyWhenNothingResolved(t *testing.T) {
	assert.Equal(t, Persona(""), PersonaFromContext(context.Background()))
}

func personaReq(extra map[string]any) mcp.Request {
	return requestWithExtra(&mcp.RequestExtra{TokenInfo: &sdkauth.TokenInfo{UserID: "u", Extra: extra}})
}

func TestPersonaMiddleware_ResolvesPersonaFromCredential(t *testing.T) {
	for raw, want := range map[string]Persona{"swarm_operator": PersonaSwarmOperator, "reader": PersonaReader} {
		var got Persona
		next := mcp.MethodHandler(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
			got = PersonaFromContext(ctx)
			return nil, nil
		})
		_, err := PersonaMiddleware()(next)(context.Background(), "tools/call", personaReq(map[string]any{auth.TokenInfoPersonaKey: raw}))
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestPersonaMiddleware_PersonaLessOrUnknownCredential_Forbidden(t *testing.T) {
	cases := map[string]map[string]any{
		"nil extra":        nil,
		"empty persona":    {auth.TokenInfoPersonaKey: ""},
		"agent forged":     {auth.TokenInfoPersonaKey: "agent"},
		"unknown":          {auth.TokenInfoPersonaKey: "root"},
		"wrong type":       {auth.TokenInfoPersonaKey: 7},
		"unverified claim": {caller.WhagentClaimExtraKey: "not a claim"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			var nextCalled bool
			next := mcp.MethodHandler(func(context.Context, string, mcp.Request) (mcp.Result, error) {
				nextCalled = true
				return nil, nil
			})
			_, err := PersonaMiddleware()(next)(context.Background(), "tools/call", personaReq(extra))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "forbidden")
			assert.False(t, nextCalled)
		})
	}
}
