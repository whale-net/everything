package server

import (
	"context"
	"errors"
	"net/http"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/libs/go/grpcauth"
)

// tokenExtraKey holds the caller's raw Keycloak token on the request's
// TokenInfo so tools can forward it to the registry.
const tokenExtraKey = "app_registry.mcp.bearer"

// ErrNoBearerToken refuses a tool call that carries no caller token; it is
// returned before any registry call is made.
var ErrNoBearerToken = errors.New("app-registry mcp: no bearer token on this call")

// errInvalidToken wraps ErrInvalidToken so the SDK answers 401.
var errInvalidToken = invalidTokenError{}

type invalidTokenError struct{}

func (invalidTokenError) Error() string { return "app-registry mcp: invalid or expired credential" }
func (invalidTokenError) Unwrap() error { return sdkauth.ErrInvalidToken }

// HTTPAuth rejects any request without a verifiable Keycloak bearer token
// and otherwise records the token for passthrough. There is no anonymous
// path and no service-account fallback.
func HTTPAuth(v grpcauth.TokenVerifier, resourceMetadataURL string) func(http.Handler) http.Handler {
	verify := func(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		claims, err := v.Verify(ctx, token)
		if err != nil || claims == nil {
			return nil, errInvalidToken
		}
		return &sdkauth.TokenInfo{UserID: claims.Subject, Extra: map[string]any{tokenExtraKey: token}}, nil
	}
	return sdkauth.RequireBearerToken(verify, &sdkauth.RequireBearerTokenOptions{
		ResourceMetadataURL:    resourceMetadataURL,
		AllowMissingExpiration: true,
	})
}

// BearerToken returns the caller's verified token carried by req.
func BearerToken(req mcp.Request) (string, bool) {
	if req == nil {
		return "", false
	}
	extra := req.GetExtra()
	if extra == nil || extra.TokenInfo == nil {
		return "", false
	}
	tok, _ := extra.TokenInfo.Extra[tokenExtraKey].(string)
	return tok, tok != ""
}

// CallerContext returns ctx carrying the caller's token for every outbound
// registry RPC, or ErrNoBearerToken when req has none.
func CallerContext(ctx context.Context, req mcp.Request) (context.Context, error) {
	tok, ok := BearerToken(req)
	if !ok {
		return nil, ErrNoBearerToken
	}
	return grpcauth.WithUserToken(ctx, tok), nil
}

// ToolCallCaller attributes each tool call's span and log line to the
// caller's subject.
func ToolCallCaller(req mcp.Request) (string, string, bool) {
	extra := req.GetExtra()
	if extra == nil || extra.TokenInfo == nil || extra.TokenInfo.UserID == "" {
		return "", "", false
	}
	return "subject", extra.TokenInfo.UserID, true
}

// CallerSubject returns the verified caller's subject, the identity a
// confirmation token is bound to.
func CallerSubject(req mcp.Request) (string, bool) {
	_, subject, ok := ToolCallCaller(req)
	return subject, ok
}
