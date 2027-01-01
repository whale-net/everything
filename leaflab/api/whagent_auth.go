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

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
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
	envUserIssuer      = "GRPC_OIDC_ISSUER"

	claimMethodPrefix = "/leaflab.api.v1.LeafLabAPI/"
)

// whagentAuthConfig holds the whagent-net claim settings. Any empty field
// leaves claims refused.
type whagentAuthConfig struct {
	JWKSURL  string
	Issuer   string
	Audience string
	// UserIssuer is LeafLab's own OIDC issuer; a claim's sub_iss must equal it.
	UserIssuer string
	// SetupAgentChanges enables asking for approval-gated change proposals.
	SetupAgentChanges bool
}

func (c whagentAuthConfig) complete() bool {
	return c.JWKSURL != "" && c.Issuer != "" && c.Audience != "" && c.UserIssuer != ""
}

// whagentAuthConfigFromEnv reads the LEAFLAB_API_WHAGENT_* environment
// variables and LeafLab's configured OIDC issuer.
func whagentAuthConfigFromEnv() whagentAuthConfig {
	return whagentAuthConfig{
		JWKSURL:           strings.TrimSpace(os.Getenv(envWhagentJWKSURL)),
		Issuer:            strings.TrimSpace(os.Getenv(envWhagentIssuer)),
		Audience:          strings.TrimSpace(os.Getenv(envWhagentAudience)),
		UserIssuer:        strings.TrimSpace(os.Getenv(envUserIssuer)),
		SetupAgentChanges: setupAgentChangesEnabledFromEnv(os.Getenv(envSetupAgentChangesEnabled)),
	}
}

// whagentAuth verifies whagent-net claims and enforces the closed
// claim-caller read allowlist. A nil *whagentAuth refuses every claim.
type whagentAuth struct {
	verifier          *whagent.Verifier
	issuer            string
	audience          string
	userIssuer        string
	setupAgentChanges bool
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
		verifier:          verifier,
		issuer:            cfg.Issuer,
		audience:          cfg.Audience,
		userIssuer:        cfg.UserIssuer,
		setupAgentChanges: cfg.SetupAgentChanges,
	}, nil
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
var claimReadMethods = map[string]bool{
	claimMethodPrefix + "ListBoards":               true,
	claimMethodPrefix + "ListBoardsWithState":      true,
	claimMethodPrefix + "GetBoardDetail":           true,
	claimMethodPrefix + "GetSensorReadingHistory":  true,
	claimMethodPrefix + "GetBoardFirmwareStatus":   true,
	claimMethodPrefix + "GetRegionTree":            true,
	claimMethodPrefix + "QueryReadings":            true,
	claimMethodPrefix + "GetUserSettings":          true,
	claimMethodPrefix + "ListSensorTypes":          true,
	claimMethodPrefix + "ListSensors":              true,
	claimMethodPrefix + "GetSensorChange":          true,
	claimMethodPrefix + "ListSensorChanges":        true,
	claimMethodPrefix + "ListChipTypes":            true,
	claimMethodPrefix + "GetSensorWiringHistory":   true,
	claimMethodPrefix + "GetBoardSensorTimeline":   true,
	claimMethodPrefix + "GetSetupChangeProposal":   true,
	claimMethodPrefix + "ListSetupChangeProposals": true,
	claimMethodPrefix + "ListShares":               true,
}

// claimSetupChangeMethods are the approval-gated write RPCs a claim caller may
// call only while LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED is on.
var claimSetupChangeMethods = map[string]bool{
	claimMethodPrefix + "ProposeSetupChange": true,
}

// claimDeniedMethods are actions refused to claim callers independently of
// the read/write rule: codes, firmware, ownership and credential actions.
var claimDeniedMethods = map[string]string{
	claimMethodPrefix + "CreateEnrolmentCode":     "create an enrolment code",
	claimMethodPrefix + "CreateRepairCode":        "create a re-pair code",
	claimMethodPrefix + "GetEnrolmentCodeStatus":  "check an enrolment code",
	claimMethodPrefix + "RequestDevUpload":        "upload firmware",
	claimMethodPrefix + "QueueDevOffer":           "queue a firmware update",
	claimMethodPrefix + "GetBoardFirmwareHistory": "read firmware history",
	claimMethodPrefix + "GetBrowserFlashRelease":  "read firmware",
	claimMethodPrefix + "GetBrowserFlashPart":     "read firmware",
	claimMethodPrefix + "CheckBrowserFlashBoard":  "check firmware state",
	claimMethodPrefix + "GetBrowserFlashCheckIn":  "read firmware check-in",
	claimMethodPrefix + "GetSetupAgentSettings":   "read the setup-agent change setting",
	claimMethodPrefix + "SetSetupAgentChanges":    "change the setup-agent change setting",
	claimMethodPrefix + "ApproveSetupChange":      "approve a change proposal",
	claimMethodPrefix + "DeclineSetupChange":      "decline a change proposal",
}

// claimMethodRefusal reports whether fullMethod is refused to claim callers,
// the message to return, and the operator signal cause.
func claimMethodRefusal(fullMethod string) (message, cause string, refused bool) {
	return claimMethodRefusalWithSetupAgentChanges(fullMethod, false)
}

func claimMethodRefusalWithSetupAgentChanges(fullMethod string, setupAgentChanges bool) (message, cause string, refused bool) {
	if action, denied := apitoken.CredentialDenied[fullMethod]; denied {
		return "an agent cannot " + action + "; use LeafLab's pages instead", "claim_denied_action", true
	}
	if action, denied := claimDeniedMethods[fullMethod]; denied {
		return "an agent cannot " + action + "; use LeafLab's pages instead", "claim_denied_action", true
	}
	if setupAgentChanges && claimSetupChangeMethods[fullMethod] {
		return "", "", false
	}
	if isWriteMethod(fullMethod) {
		return "the setup agent is read-only; use LeafLab's pages instead", "claim_write_refused", true
	}
	if !claimReadMethods[fullMethod] {
		return "the setup agent is read-only; use LeafLab's pages instead", "claim_read_not_allowed", true
	}
	return "", "", false
}

// verifyClaimContext verifies raw as a whagent-net claim for fullMethod,
// enforces the claim-caller allowlist before verifying, and returns ctx
// marked as a claim caller. Every refusal and verification failure emits an
// operator-visible signal naming its cause, with no token or arguments.
func (a *whagentAuth) verifyClaimContext(ctx context.Context, raw, fullMethod string) (context.Context, error) {
	if a == nil || a.verifier == nil {
		logClaimSignal(ctx, "whagent_auth_not_configured")
		return nil, status.Error(codes.Unauthenticated, "this whagent claim is not accepted here")
	}
	if msg, cause, refused := claimMethodRefusalWithSetupAgentChanges(fullMethod, a.setupAgentChanges); refused {
		logClaimSignal(ctx, cause)
		return nil, status.Error(codes.PermissionDenied, msg)
	}
	claim, err := a.verifier.Verify(ctx, raw, a.audience)
	if err != nil {
		logClaimSignal(ctx, claimFailureCause(err))
		return nil, status.Error(codes.Unauthenticated, "invalid whagent claim")
	}
	if claim.SubjectIssuer != a.userIssuer {
		logClaimSignal(ctx, "claim_subject_issuer_mismatch")
		return nil, status.Error(codes.Unauthenticated, "invalid whagent claim")
	}
	ctx = withClaimCaller(ctx, claim)
	ctx = context.WithValue(ctx, setupAgentChangesFlagKey{}, a.setupAgentChanges)
	// The on-behalf-of subject is resolved as that user; the claim's act is never consulted.
	ctx = grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Issuer: a.userIssuer, Subject: claim.Subject})
	return ctx, nil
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

// logClaimSignal emits the operator-visible refusal/failure signal for a
// claim caller, naming only the cause.
func logClaimSignal(ctx context.Context, cause string) {
	ctx, span := logging.Tracer("leaflab-api/whagent_auth").Start(ctx, "whagent.claim.refused")
	defer span.End()
	span.SetAttributes(attribute.String("whagent.claim.refusal_cause", cause))
	span.AddEvent("whagent claim refused", trace.WithAttributes(attribute.String("cause", cause)))
	logging.Get("whagent_auth").WarnContext(ctx, "whagent claim refused", "cause", cause)
}
