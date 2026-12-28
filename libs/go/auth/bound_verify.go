package auth

import (
	"context"
	"net/http"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
)

// BoundTokenVerifier is TokenVerifier for URL-bound credentials: it accepts
// only a token bound to exactly resource, which must already be canonical.
// Failures and the returned TokenInfo are the same as TokenVerifier's, so
// pair it with AllowMissingExpiration: the store enforces any expiry.
func BoundTokenVerifier(store BoundCredentialStore, resource string) sdkauth.TokenVerifier {
	return func(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		identity, cred, err := store.Verify(ctx, token, resource)
		if err != nil {
			return nil, errInvalidToken
		}
		return &sdkauth.TokenInfo{
			UserID: identity,
			Extra:  map[string]any{TokenInfoPersonaKey: cred.Persona},
		}, nil
	}
}
