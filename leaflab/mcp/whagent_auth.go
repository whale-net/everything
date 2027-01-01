package main

// whagent_auth.go is leaflab-mcp's whagent-net claim authentication path:
// it detects a whagent-net Claim bearer (libs/go/whagent), verifies it
// against whagent-net's JWKS and this MCP server's claim audience, forwards
// it to leaflab-api as the credential, and restricts claim callers to the
// closed claimToolAllowlist. Unset settings refuse every claim (see ENV.md).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"strings"

	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	envWhagentJWKSURL  = "LEAFLAB_MCP_WHAGENT_JWKS_URL"
	envWhagentIssuer   = "LEAFLAB_MCP_WHAGENT_ISSUER"
	envWhagentAudience = "LEAFLAB_MCP_WHAGENT_AUDIENCE"
)

// claimToolAllowlist is the closed set of MCP tool names a verified
// whagent-net claim caller may be offered and call. Tools absent from it are
// filtered out of tools/list and refused on tools/call.
var claimToolAllowlist = map[string]bool{}

// whagentAuthConfig holds the whagent-net claim settings. Any empty field
// leaves claims refused.
type whagentAuthConfig struct {
	JWKSURL  string
	Issuer   string
	Audience string
}

func (c whagentAuthConfig) complete() bool {
	return c.JWKSURL != "" && c.Issuer != "" && c.Audience != ""
}

// whagentAuthConfigFromEnv reads the LEAFLAB_MCP_WHAGENT_* environment
// variables.
func whagentAuthConfigFromEnv() whagentAuthConfig {
	return whagentAuthConfig{
		JWKSURL:  strings.TrimSpace(os.Getenv(envWhagentJWKSURL)),
		Issuer:   strings.TrimSpace(os.Getenv(envWhagentIssuer)),
		Audience: strings.TrimSpace(os.Getenv(envWhagentAudience)),
	}
}

// whagentAuth verifies whagent-net claims and enforces the claim-caller
// tool allowlist. A nil *whagentAuth refuses every claim.
type whagentAuth struct {
	verifier *whagent.Verifier
	issuer   string
	audience string
}

// newWhagentAuth builds the claim path from cfg. It returns (nil, nil) when
// cfg is incomplete, which leaves claims refused, and an error only when a
// complete configuration cannot be constructed.
func newWhagentAuth(ctx context.Context, cfg whagentAuthConfig, logger *slog.Logger) (*whagentAuth, error) {
	if !cfg.complete() {
		return nil, nil
	}
	verifier, err := whagent.NewVerifier(ctx, cfg.JWKSURL, cfg.Issuer)
	if err != nil {
		return nil, err
	}
	if logger != nil {
		logger.Info("whagent-net claim authentication enabled", "issuer", cfg.Issuer, "audience", cfg.Audience)
	}
	return &whagentAuth{
		verifier: verifier,
		issuer:   cfg.Issuer,
		audience: cfg.Audience,
	}, nil
}

// isWhagentClaim reports whether raw is shaped like a whagent-net claim JWT
// whose unverified iss is this server's configured whagent issuer.
func (a *whagentAuth) isWhagentClaim(raw string) bool {
	if a == nil || a.issuer == "" {
		return false
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[1] == "" {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var header struct {
		Issuer string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &header); err != nil {
		return false
	}
	return header.Issuer == a.issuer
}

// claimCallerKey marks a request whose bearer was a verified whagent-net
// claim.
type claimCallerKey struct{}

// claimCallerFromContext returns the verified whagent-net claim behind the
// request, if this is a claim caller.
func claimCallerFromContext(ctx context.Context) (*whagent.Claim, bool) {
	claim, ok := ctx.Value(claimCallerKey{}).(*whagent.Claim)
	return claim, ok && claim != nil
}

func withClaimCaller(ctx context.Context, claim *whagent.Claim) context.Context {
	return context.WithValue(ctx, claimCallerKey{}, claim)
}

// claimToolAllowed reports whether tool name is in the closed claim-caller
// allowlist.
func claimToolAllowed(name string) bool {
	return claimToolAllowlist[name]
}
