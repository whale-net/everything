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
	"errors"
	"log/slog"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	envWhagentJWKSURL  = "LEAFLAB_MCP_WHAGENT_JWKS_URL"
	envWhagentIssuer   = "LEAFLAB_MCP_WHAGENT_ISSUER"
	envWhagentAudience = "LEAFLAB_MCP_WHAGENT_AUDIENCE"

	envSetupAgentChangesEnabled = "LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED"

	// claimCallerOrigin marks a caller authenticated by a whagent-net claim.
	claimCallerOrigin = "whagent_claim"
)

// claimToolAllowlist is the closed set of MCP tool names a verified
// whagent-net claim caller may be offered and call. Tools absent from it are
// filtered out of tools/list and refused on tools/call. Setup-help read tools
// append their names here; change and credential tools never belong here.
var claimToolAllowlist = map[string]bool{
	"find_locations":            true,
	"find_sensors":              true,
	"reading_summary":           true,
	"reading_series":            true,
	"list_boards":               true,
	"list_shares":               true,
	"get_board":                 true,
	"list_chip_types":           true,
	"list_sensor_changes":       true,
	"get_sensor_change":         true,
	"get_sensor_wiring_history": true,
	"list_board_types":          true,
	"get_board_description":     true,
	"get_wiring":                true,
	"troubleshoot_board":        true,
	"diagnose_board":            true,
	"plan_mux_wiring":           true,
}

// claimSetupChangeTools are the approval-gated proposal tools offered to a
// claim caller only while LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED is on.
var claimSetupChangeTools = map[string]bool{
	toolGetBoardConfiguration: true,
	toolProposeBoardChange:    true,
	toolGetBoardChangeStatus:  true,
}

func setupAgentChangesEnabled() bool {
	return strings.TrimSpace(os.Getenv(envSetupAgentChangesEnabled)) == "true"
}

// claimSecretTools are tools that accept or return a password, credential or
// one-time code; a claim caller is never offered them.
var claimSecretTools = map[string]bool{
	"create_enrolment_code":     true,
	"create_repair_code":        true,
	"get_enrolment_code_status": true,
}

// claimToolRefusal returns the refusal message and operator-signal cause for
// a claim caller calling tool name, or refused=false when name is allowed.
func claimToolRefusal(name string) (message, cause string, refused bool) {
	if claimToolAllowed(name) {
		return "", "", false
	}
	if claimSecretTools[name] {
		return "an agent cannot use enrolment or re-pair codes; use LeafLab's pages instead", "claim_secret_tool_refused", true
	}
	return "this tool is not offered to the setup agent; use LeafLab's pages instead", "claim_tool_not_allowed", true
}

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

// whagentAuthConfigFromConfig reads the claim settings off Config.
func whagentAuthConfigFromConfig(cfg Config) whagentAuthConfig {
	return whagentAuthConfig{
		JWKSURL:  strings.TrimSpace(cfg.WhagentJWKSURL),
		Issuer:   strings.TrimSpace(cfg.WhagentIssuer),
		Audience: strings.TrimSpace(cfg.WhagentAudience),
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

// looksLikeWhagentClaim reports whether raw carries a whagent-net claim's
// private fields. It only selects the verifier and never grants access.
func looksLikeWhagentClaim(raw string) bool {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[1] == "" {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		SubjectIssuer string          `json:"sub_iss"`
		Actor         json.RawMessage `json:"act"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return false
	}
	return claims.SubjectIssuer != "" || len(claims.Actor) > 0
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
	if claimToolAllowlist[name] {
		return true
	}
	return setupAgentChangesEnabled() && claimSetupChangeTools[name]
}

// authenticate verifies raw as a whagent-net claim and returns a context that
// forwards the claim itself to leaflab-api as the credential. It logs the
// refusal cause on failure and never logs the token.
func (a *whagentAuth) authenticate(ctx context.Context, raw string) (context.Context, bool) {
	if a == nil || a.verifier == nil {
		logClaimSignal(ctx, "whagent_auth_not_configured", "")
		return ctx, false
	}
	claim, err := a.verifier.Verify(ctx, raw, a.audience)
	if err != nil {
		logClaimSignal(ctx, claimFailureCause(err), "")
		return ctx, false
	}
	ctx = WithCaller(ctx, CallerIdentity{Identity: claim.Subject, Origin: claimCallerOrigin})
	ctx = withClaimCaller(ctx, claim)
	ctx = withRawCredential(ctx, raw)
	ctx = withUserToken(ctx, raw)
	return ctx, true
}

// claimFailureCause names a claim verification failure for the operator
// signal, never including the token.
func claimFailureCause(err error) string {
	switch {
	case errors.Is(err, whagent.ErrInvalidSignature):
		return "claim_invalid_signature_or_jwks_unreachable"
	case errors.Is(err, whagent.ErrInvalidAudience):
		return "claim_wrong_audience"
	case errors.Is(err, whagent.ErrExpired):
		return "claim_expired"
	case errors.Is(err, whagent.ErrMissingClaim):
		return "claim_missing_field"
	case errors.Is(err, whagent.ErrUnknownIssuer):
		return "claim_unknown_issuer"
	default:
		return "claim_verification_failed"
	}
}

// logClaimSignal emits the operator-visible refusal/failure signal, naming
// only the cause and optional tool name.
func logClaimSignal(ctx context.Context, cause, tool string) {
	ctx, span := logging.Tracer("leaflab-mcp/whagent_auth").Start(ctx, "whagent.claim.refused")
	defer span.End()
	attrs := []attribute.KeyValue{attribute.String("whagent.claim.refusal_cause", cause)}
	logAttrs := []any{"cause", cause}
	if tool != "" {
		attrs = append(attrs, attribute.String("mcp.tool", tool))
		logAttrs = append(logAttrs, "tool", tool)
	}
	span.SetAttributes(attrs...)
	span.AddEvent("whagent claim refused", trace.WithAttributes(attrs...))
	logging.Get("whagent_auth").WarnContext(ctx, "whagent claim refused", logAttrs...)
}

// claimToolGateMiddleware filters tools/list and refuses tools/call for claim
// callers outside claimToolAllowlist. Non-claim callers pass through untouched.
func claimToolGateMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if _, isClaim := claimCallerFromContext(ctx); !isClaim {
				return next(ctx, method, req)
			}
			switch method {
			case "tools/call":
				name := "unknown"
				if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil && p.Name != "" {
					name = p.Name
				}
				if msg, cause, refused := claimToolRefusal(name); refused {
					logClaimSignal(ctx, cause, name)
					return nil, errors.New(msg)
				}
				return next(ctx, method, req)
			case "tools/list":
				res, err := next(ctx, method, req)
				if err != nil {
					return res, err
				}
				if lr, ok := res.(*mcp.ListToolsResult); ok && lr != nil {
					kept := make([]*mcp.Tool, 0, len(lr.Tools))
					for _, t := range lr.Tools {
						if t != nil && claimToolAllowed(t.Name) {
							kept = append(kept, t)
						}
					}
					lr.Tools = kept
				}
				return res, nil
			default:
				return next(ctx, method, req)
			}
		}
	}
}
