package tools

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/whagent_net/mcpidentity"
)

func frameworkIdentityContext() context.Context {
	return mcpidentity.ContextWithIdentity(context.Background(),
		mcpidentity.Identity{Iss: "https://keycloak.example.test/realms/whagent", Sub: "framework-operator"})
}

func TestResolveFrameworkGrantToken_ManualTokenPath_IsNoOp(t *testing.T) {
	ctx := grpcauth.WithUserToken(context.Background(), "callers-own-token")
	grant := &fakeGrantSource{}

	outCtx, err := resolveFrameworkGrantToken(ctx, grant)

	require.NoError(t, err)
	assert.True(t, ctx == outCtx) //nolint:staticcheck // the caller's ctx is forwarded untouched
	assert.Empty(t, grant.calls)
}

func TestResolveFrameworkGrantToken_Consented_AcquiresFrameworkScopeToken(t *testing.T) {
	grant := &fakeGrantSource{
		tokenFunc: func(context.Context, string, string) (*oauth2.Token, error) {
			return &oauth2.Token{AccessToken: "framework-tok"}, nil
		},
	}

	outCtx, err := resolveFrameworkGrantToken(frameworkIdentityContext(), grant)

	require.NoError(t, err)
	assert.Equal(t, []fakeTokenSourceCall{{subject: "framework-operator", grant: "whagent_net"}}, grant.calls)
	assertForwardsToken(t, outCtx, "framework-tok")
}

func TestResolveFrameworkGrantToken_UnusableGrant_NamesScopeAndConsentRoute(t *testing.T) {
	for name, sentinel := range map[string]error{
		"not consented": grpcauth.ErrGrantNotFound,
		"revoked":       grpcauth.ErrGrantRevoked,
		"needs reauth":  grpcauth.ErrGrantNeedsReauth,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := frameworkIdentityContext()
			grant := &fakeGrantSource{
				tokenFunc: func(context.Context, string, string) (*oauth2.Token, error) {
					return nil, fmt.Errorf("grpcauth: %w", sentinel)
				},
			}

			outCtx, err := resolveFrameworkGrantToken(ctx, grant)

			require.ErrorIs(t, err, sentinel)
			assert.Contains(t, err.Error(), "/mcp/consent?scope=whagent_net")
			assert.True(t, ctx == outCtx, "no credential may be attached on failure") //nolint:staticcheck
			assert.Len(t, grant.calls, 1, "no retry or substitute grant")
		})
	}
}

func TestResolveFrameworkGrantToken_Unconfigured_FailsWithoutPanic(t *testing.T) {
	var typedNil *grpcauth.DelegatedGrantSource // what mcp/main.go passes when unconfigured
	for name, grant := range map[string]GrantSource{"nil interface": nil, "nil source pointer": typedNil} {
		t.Run(name, func(t *testing.T) {
			ctx := frameworkIdentityContext()

			outCtx, err := resolveFrameworkGrantToken(ctx, grant)

			require.ErrorContains(t, err, "not configured")
			assert.ErrorContains(t, err, "whagent_net")
			assert.True(t, ctx == outCtx) //nolint:staticcheck
		})
	}
}
