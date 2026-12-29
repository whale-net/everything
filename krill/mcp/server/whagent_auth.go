package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/whale-net/everything/krill/caller"
	"github.com/whale-net/everything/libs/go/whagent"
)

// errWhagentTokenInvalid is the one error for every refused agent token, so a
// caller cannot tell which check failed.
var errWhagentTokenInvalid = fmt.Errorf("mcp: invalid, expired, or unverifiable whagent-net credential: %w", sdkauth.ErrInvalidToken)

// isWhagentShapedToken reports whether token is shaped like a JWT: exactly
// three non-empty, dot-separated segments. An opaque credential has no dots.
func isWhagentShapedToken(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
	}
	return true
}

// peekIssuer returns the unverified `iss` claim of a JWT-shaped token, or
// "" when the payload does not decode. It is used only to pick which
// verifier sees the token -- never to grant access.
func peekIssuer(token string) string {
	var claims struct {
		Iss string `json:"iss"`
	}
	if !peekPayload(token, &claims) {
		return ""
	}
	return claims.Iss
}

// peekSoleAudience returns the unverified `aud` of a JWT that has exactly one.
// It decodes the same type Verifier does, so both read the same audience.
func peekSoleAudience(token string) (string, bool) {
	var claim whagent.Claim
	if !peekPayload(token, &claim) || len(claim.Audience) != 1 {
		return "", false
	}
	return claim.Audience[0], true
}

// peekPayload decodes a JWT's payload into v without verifying anything.
func peekPayload(token string, v any) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	return err == nil && json.Unmarshal(payload, v) == nil
}

// bearerToken returns r's bearer token (RFC 6750), or "" if it has none.
func bearerToken(r *http.Request) string {
	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "bearer") {
		return ""
	}
	return fields[1]
}

// whagentTokenVerifier verifies a token for audience. The verified claim goes
// where PersonaMiddleware and krill/caller look for it.
func whagentTokenVerifier(verifier *whagent.Verifier, audience string) sdkauth.TokenVerifier {
	return func(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		claim, err := verifier.Verify(ctx, token, audience)
		if err != nil {
			return nil, errWhagentTokenInvalid
		}
		return &sdkauth.TokenInfo{
			UserID:     claim.Subject,
			Expiration: claim.Expiry.Time(),
			Extra:      map[string]any{caller.WhagentClaimExtraKey: claim},
		}, nil
	}
}
