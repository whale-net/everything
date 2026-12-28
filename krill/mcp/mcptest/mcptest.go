// Package mcptest serves one MCP server over real HTTP for tests that need a
// caller identity the /mcp endpoint does not hand out: an agent acting for
// someone else, authenticated by a whagent-net claim.
package mcptest

import (
	"context"
	"net/http"
	"strings"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/krill/caller"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/libs/go/whagent"
)

// Handler serves srv at every path. A token with dots is a whagent-net claim
// for audience; any other token is looked up in credentials.
func Handler(srv *mcp.Server, credentials auth.CredentialStore, verifier *whagent.Verifier, audience string) http.Handler {
	credential := auth.TokenVerifier(credentials)
	verify := func(ctx context.Context, token string, r *http.Request) (*sdkauth.TokenInfo, error) {
		if !strings.Contains(token, ".") {
			return credential(ctx, token, r)
		}
		claim, err := verifier.Verify(ctx, token, audience)
		if err != nil {
			return nil, sdkauth.ErrInvalidToken
		}
		return &sdkauth.TokenInfo{
			UserID:     claim.Subject,
			Expiration: claim.Expiry.Time(),
			Extra:      map[string]any{caller.WhagentClaimExtraKey: claim},
		}, nil
	}
	opts := &sdkauth.RequireBearerTokenOptions{AllowMissingExpiration: true}
	return sdkauth.RequireBearerToken(verify, opts)(mcpobs.NewStreamableHandler(srv))
}
