package main

// whagent_auth.go is leaflab-api's whagent-net claim authentication path:
// it detects a whagent-net Claim bearer (libs/go/whagent), verifies it
// against whagent-net's JWKS and this API's claim audience, and marks the
// call as a claim caller so the selective interceptors enforce the closed
// read-only allowlist. Unset settings refuse every claim (see ENV.md).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	envWhagentJWKSURL  = "LEAFLAB_API_WHAGENT_JWKS_URL"
	envWhagentIssuer   = "LEAFLAB_API_WHAGENT_ISSUER"
	envWhagentAudience = "LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE"
)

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

// whagentAuthConfigFromEnv reads the LEAFLAB_API_WHAGENT_* environment
// variables.
func whagentAuthConfigFromEnv() whagentAuthConfig {
	return whagentAuthConfig{
		JWKSURL:  strings.TrimSpace(os.Getenv(envWhagentJWKSURL)),
		Issuer:   strings.TrimSpace(os.Getenv(envWhagentIssuer)),
		Audience: strings.TrimSpace(os.Getenv(envWhagentAudience)),
	}
}

// whagentAuth verifies whagent-net claims and enforces the closed
// claim-caller read allowlist. A nil *whagentAuth refuses every claim.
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
	return &whagentAuth{verifier: verifier, issuer: cfg.Issuer, audience: cfg.Audience}, nil
}

// isWhagentClaim reports whether raw is shaped like a whagent-net claim JWT
// whose unverified iss is this API's configured whagent issuer. A Keycloak
// token's iss is the realm URL, so the two never overlap.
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

// claimCallerKey marks a call whose bearer was a verified whagent-net claim.
type claimCallerKey struct{}

// claimCallerFromContext returns the verified whagent-net claim behind the
// call, if this is a claim caller.
func claimCallerFromContext(ctx context.Context) (*whagent.Claim, bool) {
	claim, ok := ctx.Value(claimCallerKey{}).(*whagent.Claim)
	return claim, ok && claim != nil
}

func withClaimCaller(ctx context.Context, claim *whagent.Claim) context.Context {
	return context.WithValue(ctx, claimCallerKey{}, claim)
}

// claimReadMethods is the explicit closed allowlist of RPCs a claim caller
// may call. Every method absent from it is refused, including every write.
// TODO(Implementation): populate with the read RPCs claim callers may call.
var claimReadMethods = map[string]bool{}

// claimMethodRefusal reports whether fullMethod is refused to claim callers
// and the message to return. Credential-denied actions are refused
// independently of the allowlist so a later change cannot open them.
func claimMethodRefusal(fullMethod string) (string, bool) {
	if action, denied := apitoken.CredentialDenied[fullMethod]; denied {
		return "an agent cannot " + action + "; use LeafLab's pages instead", true
	}
	if !claimReadMethods[fullMethod] {
		return "the setup agent is read-only; use LeafLab's pages instead", true
	}
	return "", false
}

// verifyClaimContext verifies raw as a whagent-net claim for fullMethod,
// enforces the claim-caller allowlist before verifying, and returns ctx
// marked as a claim caller. Every refusal and verification failure emits an
// operator-visible signal naming its cause, with no token or arguments.
func (a *whagentAuth) verifyClaimContext(ctx context.Context, raw, fullMethod string) (context.Context, error) {
	if a == nil || a.verifier == nil {
		logClaimSignal(ctx, "whagent_auth_not_configured", nil)
		return nil, status.Error(codes.Unauthenticated, "this whagent claim is not accepted here")
	}
	if msg, refused := claimMethodRefusal(fullMethod); refused {
		logClaimSignal(ctx, "claim_method_refused", nil)
		return nil, status.Error(codes.PermissionDenied, msg)
	}
	claim, err := a.verifier.Verify(ctx, raw, a.audience)
	if err != nil {
		logClaimSignal(ctx, claimFailureCause(err), err)
		return nil, status.Error(codes.Unauthenticated, "invalid whagent claim")
	}
	ctx = withClaimCaller(ctx, claim)
	// The on-behalf-of subject is resolved as that user by the handlers;
	// TODO(Implementation): require claim.SubjectIssuer to equal LeafLab's
	// configured OIDC issuer before resolving a leaflab_user row.
	ctx = grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Issuer: claim.Issuer, Subject: claim.Subject})
	return ctx, nil
}

// claimFailureCause names a claim verification failure for the operator
// signal, never including the token.
func claimFailureCause(err error) string {
	switch {
	case errors.Is(err, whagent.ErrInvalidSignature):
		return "claim_invalid_signature_or_jwks_unavailable"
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

// logClaimSignal emits the operator-visible refusal/failure signal for a
// claim caller, naming only the cause.
func logClaimSignal(ctx context.Context, cause string, err error) {
	logger := logging.Get("whagent_auth")
	if err != nil {
		logger.WarnContext(ctx, "whagent claim refused", "cause", cause, "error", err)
		return
	}
	logger.WarnContext(ctx, "whagent claim refused", "cause", cause)
}
